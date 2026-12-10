package handler

import (
	"context"

	bookingv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/booking/v1"

	"github.com/viettechno/vietgara-backend/internal/booking/usecase"
	"github.com/viettechno/vietgara-backend/internal/middleware"
	"github.com/viettechno/vietgara-backend/internal/platform/feature"
)

// OwnerServer implements bookingv1.BookingOwnerServiceServer: the owner's chain
// page (Release 14.1, FR-BKG-11).
type OwnerServer struct {
	bookingv1.UnimplementedBookingOwnerServiceServer

	uc *usecase.PublicUseCase
}

// NewOwnerServer wires the handler to its use case.
func NewOwnerServer(uc *usecase.PublicUseCase) *OwnerServer { return &OwnerServer{uc: uc} }

// OwnerPolicies declares the owner's calls as user-level: a verified user, no
// garage. The use case refuses a user who owns no garage. The chain page is no
// part of the plan feature booking: it is set before any garage takes bookings.
func OwnerPolicies() middleware.Policies {
	return middleware.InFeature(feature.Core, middleware.Policies{
		bookingv1.BookingOwnerService_GetBookingOwnerPage_FullMethodName:    middleware.UserMethod(),
		bookingv1.BookingOwnerService_UpdateBookingOwnerPage_FullMethodName: middleware.UserMethod(),
	})
}

// GetBookingOwnerPage returns the owner's chain page address and its garages.
func (s *OwnerServer) GetBookingOwnerPage(ctx context.Context, _ *bookingv1.GetBookingOwnerPageRequest) (*bookingv1.BookingOwnerPage, error) {
	return run(ctx, func(userID string) (*bookingv1.BookingOwnerPage, error) {
		page, err := s.uc.GetOwnerPage(ctx, userID)
		if err != nil {
			return nil, err
		}

		return ownerPageToProto(page), nil
	})
}

// UpdateBookingOwnerPage sets the chain page address.
func (s *OwnerServer) UpdateBookingOwnerPage(ctx context.Context, req *bookingv1.UpdateBookingOwnerPageRequest) (*bookingv1.BookingOwnerPage, error) {
	return run(ctx, func(userID string) (*bookingv1.BookingOwnerPage, error) {
		page, err := s.uc.UpdateOwnerPage(ctx, userID, req.GetSlug())
		if err != nil {
			return nil, err
		}

		return ownerPageToProto(page), nil
	})
}

func ownerPageToProto(p usecase.OwnerPage) *bookingv1.BookingOwnerPage {
	return &bookingv1.BookingOwnerPage{Slug: p.Slug, Garages: ownerGaragesToProto(p.Garages)}
}
