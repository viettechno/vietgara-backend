package handler

import (
	"context"

	bookingv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/booking/v1"
	commonv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/common/v1"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/internal/booking/usecase"
	"github.com/viettechno/vietgara-backend/internal/middleware"
	"github.com/viettechno/vietgara-backend/internal/platform/access"
	"github.com/viettechno/vietgara-backend/internal/platform/feature"
	"github.com/viettechno/vietgara-backend/internal/platform/httpapi"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
	"github.com/viettechno/vietgara-backend/pkg/baytype"
	"github.com/viettechno/vietgara-backend/pkg/converter"
)

// BayServer implements bookingv1.BayServiceServer (Release 14.3).
type BayServer struct {
	bookingv1.UnimplementedBayServiceServer

	uc *usecase.UseCase
}

// NewBayServer wires the handler to its use case.
func NewBayServer(uc *usecase.UseCase) *BayServer {
	return &BayServer{uc: uc}
}

// BayPolicies declares what every RPC of the bay service requires in its garage:
// booking.read lists the bays and garage.write creates and edits them (LLD
// 12.7). Every RPC is part of the plan feature booking, and is run again once on a
// lost deadlock.
func BayPolicies() middleware.Policies {
	read, write := access.Requires(access.BookingRead), access.Requires(access.GarageWrite)

	return middleware.Retrying(middleware.InFeature(feature.Booking, middleware.Policies{
		bookingv1.BayService_ListBays_FullMethodName:  middleware.GarageMethod(read),
		bookingv1.BayService_CreateBay_FullMethodName: middleware.GarageMethod(write),
		bookingv1.BayService_UpdateBay_FullMethodName: middleware.GarageMethod(write),
	}))
}

func bayToProto(b *domain.Bay) *bookingv1.Bay {
	return &bookingv1.Bay{
		Id: b.ID, GarageId: b.GarageID, Name: b.Name, Type: b.Type.ToProto(), IsActive: b.IsActive, SortOrder: toInt32(b.SortOrder),
		CreatedAt: converter.TimeToProto(b.CreatedAt), UpdatedAt: converter.TimeToProto(b.UpdatedAt),
	}
}

// bayType reads the type of a request; a value the API does not define is refused.
func bayType(t commonv1.BayType) (baytype.Type, error) {
	v, ok := baytype.FromProto(t)
	if !ok {
		return baytype.None, apperror.Validation("bay.type", apperror.IssueInvalid, "type is not a bay type")
	}

	return v, nil
}

// ListBays lists the garage's bays.
//
//nolint:dupl // one list RPC per resource, each with its own request and response types
func (s *BayServer) ListBays(ctx context.Context, req *bookingv1.ListBaysRequest) (*bookingv1.ListBaysResponse, error) {
	return run(ctx, func(string) (*bookingv1.ListBaysResponse, error) {
		bays, err := s.uc.ListBays(ctx, req.GetGarageId(), req.GetIncludeInactive())
		if err != nil {
			return nil, err
		}

		resp := &bookingv1.ListBaysResponse{Data: make([]*bookingv1.Bay, 0, len(bays))}
		for i := range bays {
			resp.Data = append(resp.Data, bayToProto(&bays[i]))
		}

		return resp, nil
	})
}

// CreateBay adds a bay.
func (s *BayServer) CreateBay(ctx context.Context, req *bookingv1.CreateBayRequest) (*bookingv1.Bay, error) {
	return run(ctx, func(actorID string) (*bookingv1.Bay, error) {
		in := req.GetBay()

		kind, err := bayType(in.GetType())
		if err != nil {
			return nil, err
		}

		b, err := s.uc.CreateBay(ctx, usecase.BayInput{
			GarageID: req.GetGarageId(), ActorID: actorID, Name: in.GetName(), Type: kind, SortOrder: int(in.GetSortOrder()),
		})
		if err != nil {
			return nil, err
		}

		httpapi.Created(ctx)

		return bayToProto(b), nil
	})
}

// UpdateBay changes the fields named by the update mask.
func (s *BayServer) UpdateBay(ctx context.Context, req *bookingv1.UpdateBayRequest) (*bookingv1.Bay, error) {
	return run(ctx, func(actorID string) (*bookingv1.Bay, error) {
		in := req.GetBay()
		update := usecase.UpdateBayRequest{GarageID: req.GetGarageId(), BayID: req.GetBayId(), ActorID: actorID}

		paths := req.GetUpdateMask().GetPaths()
		if len(paths) == 0 {
			paths = []string{"name", "type", "sort_order"}
		}

		for _, path := range paths {
			switch path {
			case "name":
				update.Fields.Name = new(in.GetName())
			case "type":
				kind, err := bayType(in.GetType())
				if err != nil {
					return nil, err
				}

				update.Fields.Type = &kind
			case "is_active":
				update.Fields.IsActive = new(in.GetIsActive())
			case "sort_order":
				update.Fields.SortOrder = new(int(in.GetSortOrder()))
			default:
				return nil, apperror.Validation("updateMask", apperror.IssueInvalid, "field "+path+" cannot be updated")
			}
		}

		b, err := s.uc.UpdateBay(ctx, update)
		if err != nil {
			return nil, err
		}

		return bayToProto(b), nil
	})
}
