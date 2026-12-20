package handler

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	bookingv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/booking/v1"
	"google.golang.org/grpc/metadata"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/internal/booking/usecase"
	"github.com/viettechno/vietgara-backend/internal/middleware"
	"github.com/viettechno/vietgara-backend/internal/platform/feature"
	"github.com/viettechno/vietgara-backend/internal/platform/httpapi"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
	"github.com/viettechno/vietgara-backend/pkg/converter"
)

// PublicServer implements bookingv1.PublicBookingServiceServer: the booking page
// for people without a user (Release 14.1).
type PublicServer struct {
	bookingv1.UnimplementedPublicBookingServiceServer

	uc *usecase.PublicUseCase
}

// NewPublicServer wires the handler to its use case.
func NewPublicServer(uc *usecase.PublicUseCase) *PublicServer { return &PublicServer{uc: uc} }

// PublicPolicies declares every call public: no access token. The plan feature
// booking is checked by the use case, which answers 404 BOOKING_PAGE_NOT_FOUND
// where the staff side answers 402 (D1, D36), so the policies name feature core.
func PublicPolicies() middleware.Policies {
	public := middleware.PublicMethod()

	return middleware.InFeature(feature.Core, middleware.Policies{
		bookingv1.PublicBookingService_GetPublicBookingPage_FullMethodName:      public,
		bookingv1.PublicBookingService_ListPublicSlots_FullMethodName:           public,
		bookingv1.PublicBookingService_CreatePublicBooking_FullMethodName:       public,
		bookingv1.PublicBookingService_ResendBookingCode_FullMethodName:         public,
		bookingv1.PublicBookingService_VerifyPublicBooking_FullMethodName:       public,
		bookingv1.PublicBookingService_GetPublicBooking_FullMethodName:          public,
		bookingv1.PublicBookingService_ReschedulePublicBooking_FullMethodName:   public,
		bookingv1.PublicBookingService_CancelPublicBooking_FullMethodName:       public,
		bookingv1.PublicBookingService_GetPublicBookingOwnerPage_FullMethodName: public,
	})
}

func publicRun[T any](fn func() (T, error)) (T, error) {
	resp, err := fn()
	if err != nil {
		var zero T

		return zero, apperror.ToGRPCError(err)
	}

	return resp, nil
}

// GetPublicBookingPage returns the garage's card, its jobs and the rules.
func (s *PublicServer) GetPublicBookingPage(ctx context.Context, req *bookingv1.GetPublicBookingPageRequest) (*bookingv1.PublicBookingPage, error) {
	return publicRun(func() (*bookingv1.PublicBookingPage, error) {
		page, err := s.uc.GetPage(ctx, req.GetSlug())
		if err != nil {
			return nil, err
		}

		return &bookingv1.PublicBookingPage{
			Garage: publicGarageToProto(page.Garage), Jobs: bookableJobsToProto(page.Jobs), ShowReferencePrices: page.Settings.ShowReferencePrices,
			Rules: &bookingv1.PublicBookingRules{
				MinLeadMinutes: toInt32(page.Settings.MinLeadMinutes), MaxAdvanceDays: toInt32(page.Settings.MaxAdvanceDays),
				CancelWindowMinutes: toInt32(page.Settings.CancelWindowMinutes),
			},
		}, nil
	})
}

// ListPublicSlots returns the free starts of a range of days.
func (s *PublicServer) ListPublicSlots(ctx context.Context, req *bookingv1.ListPublicSlotsRequest) (*bookingv1.ListPublicSlotsResponse, error) {
	return publicRun(func() (*bookingv1.ListPublicSlotsResponse, error) {
		res, err := s.uc.ListSlots(ctx, req.GetSlug(), req.GetFrom(), req.GetTo(), req.GetJobIds())
		if err != nil {
			return nil, err
		}

		resp := &bookingv1.ListPublicSlotsResponse{Data: make([]*bookingv1.PublicSlot, 0, len(res.Starts)), Timezone: res.Timezone}
		for _, start := range res.Starts {
			resp.Data = append(resp.Data, &bookingv1.PublicSlot{StartsAt: toTimestamp(start)})
		}

		return resp, nil
	})
}

// CreatePublicBooking holds a slot and e-mails the code; answers 201.
func (s *PublicServer) CreatePublicBooking(ctx context.Context, req *bookingv1.CreatePublicBookingRequest) (*bookingv1.CreatePublicBookingResponse, error) {
	return publicRun(func() (*bookingv1.CreatePublicBookingResponse, error) {
		contact := req.GetContact()

		res, err := s.uc.Create(ctx, usecase.PublicCreateRequest{
			Slug: req.GetSlug(), Contact: usecase.Contact{Name: contact.GetName(), Email: contact.GetEmail(), Phone: contact.GetPhone()},
			VehiclePlate: req.GetVehiclePlate(), JobIDs: req.GetJobIds(), StartsAt: timeOf(req.GetStartsAt()),
			Description: req.GetDescription(), Locale: req.GetLocale(), CaptchaToken: req.GetCaptchaToken(),
			ClientIP: middleware.ClientIP(ctx),
		})
		if err != nil {
			return nil, err
		}

		httpapi.Created(ctx)

		return &bookingv1.CreatePublicBookingResponse{
			Id: res.BookingID, HoldExpiresAt: toTimestamp(res.HoldExpiresAt),
			CodeExpiresAt: toTimestamp(res.Challenge.ExpiresAt), ResendAvailableAt: toTimestamp(res.Challenge.ResendAt),
		}, nil
	})
}

// ResendBookingCode e-mails a new code.
func (s *PublicServer) ResendBookingCode(ctx context.Context, req *bookingv1.ResendBookingCodeRequest) (*bookingv1.ResendBookingCodeResponse, error) {
	return publicRun(func() (*bookingv1.ResendBookingCodeResponse, error) {
		c, err := s.uc.ResendCode(ctx, req.GetBookingId())
		if err != nil {
			return nil, err
		}

		return &bookingv1.ResendBookingCodeResponse{CodeExpiresAt: toTimestamp(c.ExpiresAt), ResendAvailableAt: toTimestamp(c.ResendAt)}, nil
	})
}

// VerifyPublicBooking checks the code and makes the booking real.
func (s *PublicServer) VerifyPublicBooking(ctx context.Context, req *bookingv1.VerifyPublicBookingRequest) (*bookingv1.VerifyPublicBookingResponse, error) {
	return publicRun(func() (*bookingv1.VerifyPublicBookingResponse, error) {
		res, err := s.uc.Verify(ctx, req.GetBookingId(), req.GetCode())
		if err != nil {
			return nil, err
		}

		return &bookingv1.VerifyPublicBookingResponse{
			Status: statuses[res.Status], ManageToken: res.ManageToken, Booking: publicBookingToProto(res.Booking),
		}, nil
	})
}

// GetPublicBooking returns the booking a manage token opens.
func (s *PublicServer) GetPublicBooking(ctx context.Context, req *bookingv1.GetPublicBookingRequest) (*bookingv1.PublicBooking, error) {
	return publicRun(func() (*bookingv1.PublicBooking, error) {
		b, err := s.uc.Get(ctx, req.GetManageToken())
		if err != nil {
			return nil, err
		}

		return publicBookingToProto(*b), nil
	})
}

// ReschedulePublicBooking moves the booking of a manage token.
func (s *PublicServer) ReschedulePublicBooking(ctx context.Context, req *bookingv1.ReschedulePublicBookingRequest) (*bookingv1.PublicBooking, error) {
	return publicRun(func() (*bookingv1.PublicBooking, error) {
		b, err := s.uc.Reschedule(ctx, req.GetManageToken(), timeOf(req.GetStartsAt()))
		if err != nil {
			return nil, err
		}

		return publicBookingToProto(*b), nil
	})
}

// CancelPublicBooking cancels the booking of a manage token.
func (s *PublicServer) CancelPublicBooking(ctx context.Context, req *bookingv1.CancelPublicBookingRequest) (*bookingv1.PublicBooking, error) {
	return publicRun(func() (*bookingv1.PublicBooking, error) {
		b, err := s.uc.Cancel(ctx, req.GetManageToken(), req.GetReason())
		if err != nil {
			return nil, err
		}

		return publicBookingToProto(*b), nil
	})
}

// GetPublicBookingOwnerPage lists the garages of an owner's chain page.
func (s *PublicServer) GetPublicBookingOwnerPage(ctx context.Context, req *bookingv1.GetPublicBookingOwnerPageRequest) (*bookingv1.PublicBookingOwnerPage, error) {
	return publicRun(func() (*bookingv1.PublicBookingOwnerPage, error) {
		garages, err := s.uc.PublicOwnerPage(ctx, req.GetSlug())
		if err != nil {
			return nil, err
		}

		return &bookingv1.PublicBookingOwnerPage{Garages: ownerGaragesToProto(garages)}, nil
	})
}

func publicGarageToProto(g usecase.PageGarage) *bookingv1.PublicGarage {
	return &bookingv1.PublicGarage{Name: g.Name, Address: g.Address, Phone: g.Phone, LogoUrl: g.LogoURL, Timezone: g.Timezone, Slug: g.Slug}
}

func ownerGaragesToProto(garages []usecase.OwnerGarage) []*bookingv1.OwnerPageGarage {
	out := make([]*bookingv1.OwnerPageGarage, 0, len(garages))

	for _, g := range garages {
		out = append(out, &bookingv1.OwnerPageGarage{Name: g.Name, Address: g.Address, Phone: g.Phone, Slug: g.Slug, LogoUrl: g.LogoURL})
	}

	return out
}

func publicBookingToProto(b usecase.PublicBooking) *bookingv1.PublicBooking {
	jobs := make([]*bookingv1.PublicBookingJob, 0, len(b.Jobs))
	for _, j := range b.Jobs {
		jobs = append(jobs, &bookingv1.PublicBookingJob{Id: j.ID, Name: j.Name})
	}

	return &bookingv1.PublicBooking{
		Id: b.ID, Status: statuses[b.Status], StartsAt: converter.TimeToProto(b.StartsAt), EndsAt: converter.TimeToProto(b.EndsAt),
		Timezone: b.Timezone, Garage: publicGarageToProto(b.Garage), Jobs: jobs, ContactName: b.ContactName,
		VehiclePlate: b.VehiclePlate, Description: b.Description, PhotoCount: toInt32(b.PhotoCount),
		ReadOnly: b.ReadOnly, CanAddPhoto: b.CanAddPhoto, CanChange: b.CanChange,
	}
}

// AddPhotoPath is the multipart route that adds a photo to a booking: a plain
// HTTP route beside the gateway, since a file does not travel well in JSON.
const AddPhotoPath = "/api/v1/public/bookings:add-photo"

// maxPhotoRequestBytes bounds the body read: the photo, its field and the
// multipart framing.
const maxPhotoRequestBytes = domain.MaxPhotoBytes + 64<<10

// RegisterHTTPRoutes adds the photo upload to mux.
func (s *PublicServer) RegisterHTTPRoutes(mux *runtime.ServeMux) error {
	return mux.HandlePath(http.MethodPost, AddPhotoPath, func(w http.ResponseWriter, r *http.Request, _ map[string]string) {
		s.addPhoto(w, r)
	})
}

// addPhoto reads the multipart fields manageToken and file and adds the photo. A
// file that is too large, empty, of another type or beyond the third is refused.
func (s *PublicServer) addPhoto(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxPhotoRequestBytes)

	reader, err := r.MultipartReader()
	if err != nil {
		httpapi.WriteError(w, r, apperror.Validation("body", apperror.IssueInvalid, "send multipart/form-data with manageToken and file"))

		return
	}

	var (
		token, contentType string
		content            []byte
	)

	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			httpapi.WriteError(w, r, apperror.Validation("body", apperror.IssueInvalid, "the upload is not readable or is too large"))

			return
		}

		switch part.FormName() {
		case "manageToken":
			raw, rerr := io.ReadAll(io.LimitReader(part, 512))
			if rerr != nil {
				httpapi.WriteError(w, r, apperror.Validation("manageToken", apperror.IssueInvalid, "manageToken is not readable"))

				return
			}

			token = strings.TrimSpace(string(raw))
		case "file":
			contentType = part.Header.Get("Content-Type")

			content, err = io.ReadAll(io.LimitReader(part, domain.MaxPhotoBytes+1))
			if err != nil {
				httpapi.WriteError(w, r, apperror.Validation("file", apperror.IssueInvalid, "the file is not readable"))

				return
			}
		}
	}

	ctx := withRequestIP(r)

	if err := s.uc.AddPhoto(ctx, token, content, contentType); err != nil {
		httpapi.WriteError(w, r, err)

		return
	}

	httpapi.WriteJSON(w, http.StatusCreated, map[string]any{})
}

// withRequestIP puts the client address in the context as the gateway does for
// an RPC, so that the audit entry names it.
func withRequestIP(r *http.Request) context.Context {
	ip := strings.TrimSpace(r.Header.Get("X-Real-IP"))
	if ip == "" {
		if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
			ip = host
		}
	}

	if ip == "" {
		return r.Context()
	}

	return metadata.NewIncomingContext(r.Context(), metadata.Pairs("x-real-ip", ip))
}
