package handler

import (
	"context"

	bookingv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/booking/v1"

	"github.com/viettechno/vietgara-backend/internal/booking/usecase"
	"github.com/viettechno/vietgara-backend/internal/middleware"
	"github.com/viettechno/vietgara-backend/internal/platform/access"
	"github.com/viettechno/vietgara-backend/internal/platform/feature"
	"github.com/viettechno/vietgara-backend/internal/platform/httpapi"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

// Server implements bookingv1.BookingServiceServer.
type Server struct {
	bookingv1.UnimplementedBookingServiceServer

	uc *usecase.UseCase
}

// NewServer wires the handler to its use case.
func NewServer(uc *usecase.UseCase) *Server {
	return &Server{uc: uc}
}

// Policies declares what every RPC of the booking service requires in its
// garage: booking.read reads, booking.write changes (LLD 12.7). Every RPC is
// part of the plan feature booking, and a manual booking needs an
// Idempotency-Key. A request that finds its booking moved, or loses a deadlock, is
// run again once (everything the handlers do is in the transaction).
func Policies() middleware.Policies {
	read, write := access.Requires(access.BookingRead), access.Requires(access.BookingWrite)

	return middleware.Retrying(middleware.InFeature(feature.Booking, middleware.Policies{
		bookingv1.BookingService_ListBookingSlots_FullMethodName:   middleware.GarageMethod(read),
		bookingv1.BookingService_ListBookings_FullMethodName:       middleware.GarageMethod(read),
		bookingv1.BookingService_GetBooking_FullMethodName:         middleware.GarageMethod(read),
		bookingv1.BookingService_ListBookableJobs_FullMethodName:   middleware.GarageMethod(read),
		bookingv1.BookingService_CreateBooking_FullMethodName:      middleware.IdempotentGarageMethod(write),
		bookingv1.BookingService_ConfirmBooking_FullMethodName:     middleware.GarageMethod(write),
		bookingv1.BookingService_RejectBooking_FullMethodName:      middleware.GarageMethod(write),
		bookingv1.BookingService_MarkBookingArrived_FullMethodName: middleware.GarageMethod(write),
		bookingv1.BookingService_MarkBookingNoShow_FullMethodName:  middleware.GarageMethod(write),
		bookingv1.BookingService_RescheduleBooking_FullMethodName:  middleware.GarageMethod(write),
		// The grid's move (Release 14.3, LLD 12.7): booking.write, and no
		// Idempotency-Key, since repeating it changes nothing.
		bookingv1.BookingService_MoveBooking_FullMethodName:   middleware.GarageMethod(write),
		bookingv1.BookingService_CancelBooking_FullMethodName: middleware.GarageMethod(write),
		// The permission of the document the conversion creates (quote.write or
		// repair_order.write) is checked by the use case, since the policy is fixed
		// per method.
		bookingv1.BookingService_ConvertBooking_FullMethodName:       middleware.IdempotentGarageMethod(write),
		bookingv1.BookingService_GetBookingByDocument_FullMethodName: middleware.GarageMethod(read),
	}))
}

// ListBookingSlots lists the garage's slots with their places taken (FR-BKG-02).
func (s *Server) ListBookingSlots(ctx context.Context, req *bookingv1.ListBookingSlotsRequest) (*bookingv1.ListBookingSlotsResponse, error) {
	return run(ctx, func(string) (*bookingv1.ListBookingSlotsResponse, error) {
		res, err := s.uc.ListSlots(ctx, req.GetGarageId(), req.GetFrom(), req.GetTo(), req.GetJobIds(), req.GetExcludeBookingId())
		if err != nil {
			return nil, err
		}

		resp := &bookingv1.ListBookingSlotsResponse{Data: make([]*bookingv1.BookingSlot, 0, len(res.Slots)), Timezone: res.Timezone}
		for _, slot := range res.Slots {
			resp.Data = append(resp.Data, &bookingv1.BookingSlot{
				StartsAt: toTimestamp(slot.StartsAt), EndsAt: toTimestamp(slot.EndsAt),
				Capacity: toInt32(slot.Capacity), Taken: toInt32(slot.Taken),
			})
		}

		return resp, nil
	})
}

// ListBookings returns the calendar of a range of days.
func (s *Server) ListBookings(ctx context.Context, req *bookingv1.ListBookingsRequest) (*bookingv1.ListBookingsResponse, error) {
	return run(ctx, func(string) (*bookingv1.ListBookingsResponse, error) {
		status, ok := statusFromProto(req.GetStatus())
		if !ok {
			return nil, apperror.Validation("status", apperror.IssueInvalid, "status is not a booking status")
		}

		res, err := s.uc.List(ctx, req.GetGarageId(), req.GetFrom(), req.GetTo(), status)
		if err != nil {
			return nil, err
		}

		resp := &bookingv1.ListBookingsResponse{Data: make([]*bookingv1.Booking, 0, len(res.Bookings)), Timezone: res.Timezone}
		for _, b := range res.Bookings {
			resp.Data = append(resp.Data, bookingToProto(b))
		}

		return resp, nil
	})
}

// GetBooking returns one booking.
func (s *Server) GetBooking(ctx context.Context, req *bookingv1.GetBookingRequest) (*bookingv1.Booking, error) {
	return run(ctx, func(string) (*bookingv1.Booking, error) {
		b, err := s.uc.Get(ctx, req.GetGarageId(), req.GetBookingId())
		if err != nil {
			return nil, err
		}

		return bookingToProto(b), nil
	})
}

// ListBookableJobs lists the active jobs a booking can name; a labor price only
// while the garage shows reference prices (D12).
func (s *Server) ListBookableJobs(ctx context.Context, req *bookingv1.ListBookableJobsRequest) (*bookingv1.ListBookableJobsResponse, error) {
	return run(ctx, func(string) (*bookingv1.ListBookableJobsResponse, error) {
		jobs, err := s.uc.ListBookableJobs(ctx, req.GetGarageId())
		if err != nil {
			return nil, err
		}

		return &bookingv1.ListBookableJobsResponse{Data: bookableJobsToProto(jobs)}, nil
	})
}

// CreateBooking makes a manual booking, confirmed at once.
func (s *Server) CreateBooking(ctx context.Context, req *bookingv1.CreateBookingRequest) (*bookingv1.Booking, error) {
	return run(ctx, func(actorID string) (*bookingv1.Booking, error) {
		contact := req.GetContact()

		b, err := s.uc.Create(ctx, usecase.CreateRequest{
			GarageID: req.GetGarageId(), ActorID: actorID, CustomerID: req.GetCustomerId(), VehicleID: req.GetVehicleId(),
			Contact:      usecase.Contact{Name: contact.GetName(), Email: contact.GetEmail(), Phone: contact.GetPhone()},
			VehiclePlate: req.GetVehiclePlate(), JobIDs: req.GetJobIds(), StartsAt: timeOf(req.GetStartsAt()),
			Description: req.GetDescription(), Overbook: req.GetOverbook(), BayID: req.BayId, TechnicianID: req.TechnicianId,
		})
		if err != nil {
			return nil, err
		}

		httpapi.Created(ctx)

		return bookingToProto(b), nil
	})
}

// ConfirmBooking confirms a requested booking.
func (s *Server) ConfirmBooking(ctx context.Context, req *bookingv1.ConfirmBookingRequest) (*bookingv1.Booking, error) {
	return run(ctx, func(actorID string) (*bookingv1.Booking, error) {
		return respond(s.uc.Confirm(ctx, usecase.ConfirmRequest{
			GarageID: req.GetGarageId(), BookingID: req.GetBookingId(), ActorID: actorID, BayID: req.BayId, TechnicianID: req.TechnicianId,
		}))
	})
}

// RejectBooking rejects a requested booking with a reason.
func (s *Server) RejectBooking(ctx context.Context, req *bookingv1.RejectBookingRequest) (*bookingv1.Booking, error) {
	return run(ctx, func(actorID string) (*bookingv1.Booking, error) {
		return respond(s.uc.Reject(ctx, req.GetGarageId(), req.GetBookingId(), actorID, req.GetReason()))
	})
}

// MarkBookingArrived marks a confirmed booking as arrived.
func (s *Server) MarkBookingArrived(ctx context.Context, req *bookingv1.MarkBookingArrivedRequest) (*bookingv1.Booking, error) {
	return run(ctx, func(actorID string) (*bookingv1.Booking, error) {
		return respond(s.uc.MarkArrived(ctx, req.GetGarageId(), req.GetBookingId(), actorID))
	})
}

// MarkBookingNoShow marks a confirmed booking as a no-show, after its start.
func (s *Server) MarkBookingNoShow(ctx context.Context, req *bookingv1.MarkBookingNoShowRequest) (*bookingv1.Booking, error) {
	return run(ctx, func(actorID string) (*bookingv1.Booking, error) {
		return respond(s.uc.MarkNoShow(ctx, req.GetGarageId(), req.GetBookingId(), actorID))
	})
}

// RescheduleBooking moves a booking to another slot.
//
//nolint:dupl // the move and the reschedule differ in their request types, not in the use case
func (s *Server) RescheduleBooking(ctx context.Context, req *bookingv1.RescheduleBookingRequest) (*bookingv1.Booking, error) {
	return run(ctx, func(actorID string) (*bookingv1.Booking, error) {
		return respond(s.uc.Reschedule(ctx, usecase.RescheduleRequest{
			GarageID: req.GetGarageId(), BookingID: req.GetBookingId(), ActorID: actorID,
			StartsAt: timeOf(req.GetStartsAt()), Overbook: req.GetOverbook(), BayID: req.BayId, TechnicianID: req.TechnicianId,
		}))
	})
}

// MoveBooking moves a booking to another slot, bay or technician: the grid's drag
// and drop (Release 14.3).
//
//nolint:dupl // the move and the reschedule differ in their request types, not in the use case
func (s *Server) MoveBooking(ctx context.Context, req *bookingv1.MoveBookingRequest) (*bookingv1.Booking, error) {
	return run(ctx, func(actorID string) (*bookingv1.Booking, error) {
		return respond(s.uc.Reschedule(ctx, usecase.RescheduleRequest{
			GarageID: req.GetGarageId(), BookingID: req.GetBookingId(), ActorID: actorID,
			StartsAt: timeOf(req.GetStartsAt()), Overbook: req.GetOverbook(), BayID: req.BayId, TechnicianID: req.TechnicianId,
		}))
	})
}

// CancelBooking cancels a requested or confirmed booking.
func (s *Server) CancelBooking(ctx context.Context, req *bookingv1.CancelBookingRequest) (*bookingv1.Booking, error) {
	return run(ctx, func(actorID string) (*bookingv1.Booking, error) {
		return respond(s.uc.Cancel(ctx, req.GetGarageId(), req.GetBookingId(), actorID, req.GetReason()))
	})
}

// ConvertBooking turns a confirmed or arrived booking into a quote or repair
// order.
func (s *Server) ConvertBooking(ctx context.Context, req *bookingv1.ConvertBookingRequest) (*bookingv1.Booking, error) {
	return run(ctx, func(actorID string) (*bookingv1.Booking, error) {
		return respond(s.uc.Convert(ctx, usecase.ConvertRequest{
			GarageID: req.GetGarageId(), BookingID: req.GetBookingId(), ActorID: actorID, Target: documentTypes[req.GetTarget()],
		}))
	})
}

// GetBookingByDocument finds the booking a quote or repair order came from.
func (s *Server) GetBookingByDocument(ctx context.Context, req *bookingv1.GetBookingByDocumentRequest) (*bookingv1.Booking, error) {
	return run(ctx, func(string) (*bookingv1.Booking, error) {
		return respond(s.uc.ByDocument(ctx, req.GetGarageId(), documentTypes[req.GetType()], req.GetId()))
	})
}

func respond(b usecase.BookingView, err error) (*bookingv1.Booking, error) {
	if err != nil {
		return nil, err
	}

	return bookingToProto(b), nil
}
