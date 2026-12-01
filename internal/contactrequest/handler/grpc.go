package handler

import (
	"context"

	commonv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/common/v1"
	platformv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/platform/v1"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/viettechno/vietgara-backend/internal/contactrequest/domain"
	"github.com/viettechno/vietgara-backend/internal/contactrequest/usecase"
	"github.com/viettechno/vietgara-backend/internal/middleware"
	"github.com/viettechno/vietgara-backend/internal/platform/access"
	"github.com/viettechno/vietgara-backend/internal/platform/feature"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

const (
	defaultPageSize = 20
	maxPageSize     = 100
)

// AdminServer serves ContactRequestService to platform staff (G-34).
type AdminServer struct {
	platformv1.UnimplementedContactRequestServiceServer

	uc *usecase.Admin
}

// NewAdminServer returns an AdminServer backed by uc.
func NewAdminServer(uc *usecase.Admin) *AdminServer { return &AdminServer{uc: uc} }

// Policies declares the platform permission of each RPC.
func Policies() middleware.Policies {
	return middleware.InFeature(feature.Core, middleware.Policies{
		platformv1.ContactRequestService_ListContactRequests_FullMethodName:  middleware.PlatformMethod(access.PlatformContactRequestRead),
		platformv1.ContactRequestService_UpdateContactRequest_FullMethodName: middleware.PlatformMethod(access.PlatformContactRequestWrite),
	})
}

var statusFromProto = map[platformv1.ContactRequestStatus]domain.Status{
	platformv1.ContactRequestStatus_CONTACT_REQUEST_STATUS_NEW:     domain.StatusNew,
	platformv1.ContactRequestStatus_CONTACT_REQUEST_STATUS_HANDLED: domain.StatusHandled,
}

// ListContactRequests lists the requests, newest first.
func (s *AdminServer) ListContactRequests(
	ctx context.Context, req *platformv1.ListContactRequestsRequest,
) (*platformv1.ListContactRequestsResponse, error) {
	page, size := int(req.GetPage()), int(req.GetPageSize())
	if page < 1 {
		page = 1
	}

	if size < 1 {
		size = defaultPageSize
	}

	size = min(size, maxPageSize)

	status, known := statusFromProto[req.GetStatus()]
	if !known && req.GetStatus() != platformv1.ContactRequestStatus_CONTACT_REQUEST_STATUS_UNSPECIFIED {
		return nil, apperror.ToGRPCError(apperror.Validation("status", apperror.IssueInvalid, "status is new or handled"))
	}

	res, err := s.uc.List(ctx, status, usecase.Page{Page: page, PageSize: size})
	if err != nil {
		return nil, apperror.ToGRPCError(err)
	}

	resp := &platformv1.ListContactRequestsResponse{
		Data:       make([]*platformv1.ContactRequest, 0, len(res.Requests)),
		Pagination: &commonv1.Pagination{Total: int32(res.Total), Page: int32(page), PageSize: int32(size)}, //nolint:gosec // bounded
		NewCount:   int32(res.NewCount),                                                                     //nolint:gosec // bounded
	}
	for _, r := range res.Requests {
		resp.Data = append(resp.Data, toProto(r))
	}

	return resp, nil
}

// UpdateContactRequest sets a request's status and note.
func (s *AdminServer) UpdateContactRequest(
	ctx context.Context, req *platformv1.UpdateContactRequestRequest,
) (*platformv1.UpdateContactRequestResponse, error) {
	updated, err := s.uc.Update(ctx, req.GetContactRequestId(), domain.Update{
		Status: statusFromProto[req.GetStatus()], Note: req.Note,
	})
	if err != nil {
		return nil, apperror.ToGRPCError(err)
	}

	return &platformv1.UpdateContactRequestResponse{ContactRequest: toProto(updated)}, nil
}

func toProto(r *domain.Request) *platformv1.ContactRequest {
	out := &platformv1.ContactRequest{
		Id: r.ID, Name: r.Name, GarageName: r.GarageName, Phone: r.Phone, Email: r.Email, Message: r.Message,
		Locale: r.Locale, Note: r.Note, UpdatedByName: r.UpdatedByName,
		CreatedAt: timestamppb.New(r.CreatedAt), DeleteAt: timestamppb.New(r.DeleteAt()),
		Status: platformv1.ContactRequestStatus_CONTACT_REQUEST_STATUS_NEW,
	}

	if r.Status == domain.StatusHandled {
		out.Status = platformv1.ContactRequestStatus_CONTACT_REQUEST_STATUS_HANDLED
	}

	if r.UpdatedAt != nil {
		out.UpdatedAt = timestamppb.New(*r.UpdatedAt)
	}

	return out
}
