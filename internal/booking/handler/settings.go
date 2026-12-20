// Package handler exposes the Booking module (HLD module #19) as gRPC services,
// served as REST through grpc-gateway. Authorization happens in the request
// middleware from the policies below.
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

// run calls fn with the caller's user id and converts use case errors to gRPC
// status errors.
func run[T any](ctx context.Context, fn func(actorID string) (T, error)) (T, error) {
	resp, err := fn(middleware.UserID(ctx))
	if err != nil {
		var zero T

		return zero, apperror.ToGRPCError(err)
	}

	return resp, nil
}

// SettingsServer implements bookingv1.BookingSettingsServiceServer.
type SettingsServer struct {
	bookingv1.UnimplementedBookingSettingsServiceServer

	uc *usecase.UseCase
}

// NewSettingsServer wires the handler to its use case.
func NewSettingsServer(uc *usecase.UseCase) *SettingsServer {
	return &SettingsServer{uc: uc}
}

// SettingsPolicies declares what every RPC of the settings service requires in
// its garage: any member reads, garage.write changes. Every RPC is part of the
// plan feature booking (LLD 12.7).
func SettingsPolicies() middleware.Policies {
	member, write := access.Member(), access.Requires(access.GarageWrite)

	return middleware.InFeature(feature.Booking, middleware.Policies{
		bookingv1.BookingSettingsService_GetBookingSettings_FullMethodName:    middleware.GarageMethod(member),
		bookingv1.BookingSettingsService_UpdateBookingSettings_FullMethodName: middleware.GarageMethod(write),
		bookingv1.BookingSettingsService_ListBlockedPeriods_FullMethodName:    middleware.GarageMethod(member),
		bookingv1.BookingSettingsService_CreateBlockedPeriod_FullMethodName:   middleware.GarageMethod(write),
		bookingv1.BookingSettingsService_UpdateBlockedPeriod_FullMethodName:   middleware.GarageMethod(write),
		bookingv1.BookingSettingsService_DeleteBlockedPeriod_FullMethodName:   middleware.GarageMethod(write),
	})
}

// GetBookingSettings returns the garage's booking rules.
func (s *SettingsServer) GetBookingSettings(ctx context.Context, req *bookingv1.GetBookingSettingsRequest) (*bookingv1.BookingSettings, error) {
	return run(ctx, func(string) (*bookingv1.BookingSettings, error) {
		settings, timezone, err := s.uc.GetSettings(ctx, req.GetGarageId())
		if err != nil {
			return nil, err
		}

		return settingsToProto(settings, timezone), nil
	})
}

// UpdateBookingSettings replaces the garage's booking rules.
func (s *SettingsServer) UpdateBookingSettings(ctx context.Context, req *bookingv1.UpdateBookingSettingsRequest) (*bookingv1.BookingSettings, error) {
	return run(ctx, func(actorID string) (*bookingv1.BookingSettings, error) {
		in := req.GetSettings()
		if in == nil {
			in = &bookingv1.BookingSettings{} // refused below: the switches are missing
		}

		hours, err := workingHoursFromProto(in.GetWorkingHours())
		if err != nil {
			return nil, err
		}

		update := usecase.UpdateSettingsRequest{
			GarageID: req.GetGarageId(), ActorID: actorID, Slug: in.GetSlug(), WorkingHours: hours,
			SlotMinutes: int(in.GetSlotMinutes()), CapacityPerSlot: int(in.GetCapacityPerSlot()), MaxAdvanceDays: int(in.GetMaxAdvanceDays()),
			Enabled: in.Enabled, AutoConfirm: in.AutoConfirm, ManualAfterNoShows: in.ManualAfterNoShows,
			ShowReferencePrices: in.ShowReferencePrices,
		}

		if in.MinLeadMinutes != nil {
			update.MinLeadMinutes = new(int(in.GetMinLeadMinutes()))
		}

		if in.CancelWindowMinutes != nil {
			update.CancelWindowMinutes = new(int(in.GetCancelWindowMinutes()))
		}

		settings, timezone, err := s.uc.UpdateSettings(ctx, update)
		if err != nil {
			return nil, err
		}

		return settingsToProto(settings, timezone), nil
	})
}

// ListBlockedPeriods lists the garage's holidays and closures.
//
//nolint:dupl // one list RPC per resource, each with its own request and response types
func (s *SettingsServer) ListBlockedPeriods(ctx context.Context, req *bookingv1.ListBlockedPeriodsRequest) (*bookingv1.ListBlockedPeriodsResponse, error) {
	return run(ctx, func(string) (*bookingv1.ListBlockedPeriodsResponse, error) {
		periods, err := s.uc.ListBlockedPeriods(ctx, req.GetGarageId(), req.GetIncludePast())
		if err != nil {
			return nil, err
		}

		resp := &bookingv1.ListBlockedPeriodsResponse{Data: make([]*bookingv1.BlockedPeriod, 0, len(periods))}
		for i := range periods {
			resp.Data = append(resp.Data, blockedToProto(&periods[i]))
		}

		return resp, nil
	})
}

// CreateBlockedPeriod adds a holiday or closure.
func (s *SettingsServer) CreateBlockedPeriod(ctx context.Context, req *bookingv1.CreateBlockedPeriodRequest) (*bookingv1.BlockedPeriod, error) {
	return run(ctx, func(actorID string) (*bookingv1.BlockedPeriod, error) {
		in := req.GetPeriod()

		p, err := s.uc.CreateBlockedPeriod(ctx, usecase.BlockedPeriodInput{
			GarageID: req.GetGarageId(), ActorID: actorID, StartsAt: timeOf(in.GetStartsAt()), EndsAt: timeOf(in.GetEndsAt()), Reason: in.GetReason(),
		})
		if err != nil {
			return nil, err
		}

		httpapi.Created(ctx)

		return blockedToProto(p), nil
	})
}

// UpdateBlockedPeriod changes the fields named by the update mask.
func (s *SettingsServer) UpdateBlockedPeriod(ctx context.Context, req *bookingv1.UpdateBlockedPeriodRequest) (*bookingv1.BlockedPeriod, error) {
	return run(ctx, func(actorID string) (*bookingv1.BlockedPeriod, error) {
		in := req.GetPeriod()
		update := usecase.UpdateBlockedPeriodRequest{GarageID: req.GetGarageId(), PeriodID: req.GetPeriodId(), ActorID: actorID}

		paths := req.GetUpdateMask().GetPaths()
		if len(paths) == 0 {
			paths = []string{"starts_at", "ends_at", "reason"}
		}

		for _, path := range paths {
			switch path {
			case "starts_at":
				t := timeOf(in.GetStartsAt())
				update.StartsAt = &t
			case "ends_at":
				t := timeOf(in.GetEndsAt())
				update.EndsAt = &t
			case "reason":
				update.Reason = new(in.GetReason())
			default:
				return nil, apperror.Validation("updateMask", apperror.IssueInvalid, "field "+path+" cannot be updated")
			}
		}

		p, err := s.uc.UpdateBlockedPeriod(ctx, update)
		if err != nil {
			return nil, err
		}

		return blockedToProto(p), nil
	})
}

// DeleteBlockedPeriod removes a holiday or closure.
func (s *SettingsServer) DeleteBlockedPeriod(ctx context.Context, req *bookingv1.DeleteBlockedPeriodRequest) (*bookingv1.DeleteBlockedPeriodResponse, error) {
	return run(ctx, func(actorID string) (*bookingv1.DeleteBlockedPeriodResponse, error) {
		if err := s.uc.DeleteBlockedPeriod(ctx, req.GetGarageId(), req.GetPeriodId(), actorID); err != nil {
			return nil, err
		}

		return &bookingv1.DeleteBlockedPeriodResponse{}, nil
	})
}
