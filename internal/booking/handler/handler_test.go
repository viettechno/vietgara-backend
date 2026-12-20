package handler_test

import (
	"context"
	"errors"
	"testing"
	"time"

	bookingv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/booking/v1"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/internal/booking/handler"
	"github.com/viettechno/vietgara-backend/internal/booking/usecase"
	"github.com/viettechno/vietgara-backend/internal/middleware"
	"github.com/viettechno/vietgara-backend/internal/mocks"
	"github.com/viettechno/vietgara-backend/internal/platform/access"
	"github.com/viettechno/vietgara-backend/internal/platform/auth"
	"github.com/viettechno/vietgara-backend/internal/platform/feature"
)

const (
	garageID   = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	bookingID  = "11111111-1111-1111-1111-111111111111"
	periodID   = "22222222-2222-2222-2222-222222222222"
	customerID = "33333333-3333-3333-3333-333333333333"
	vehicleID  = "44444444-4444-4444-4444-444444444444"
	jobID      = "55555555-5555-5555-5555-555555555555"
	actorID    = "66666666-6666-6666-6666-666666666666"
	zoneName   = "Asia/Ho_Chi_Minh"
)

var (
	errBoom = errors.New("boom")
	hcm     = time.FixedZone("ICT", 7*3600)
	// now is 10:00 on Wednesday 2026-12-02 in Ho Chi Minh City.
	now = time.Date(2026, time.December, 2, 3, 0, 0, 0, time.UTC)
)

func at(days, hour, minute int) time.Time {
	return time.Date(2026, time.December, 2+days, hour, minute, 0, 0, hcm)
}

type env struct {
	uc       *usecase.UseCase
	settings *handler.SettingsServer
	srv      *handler.Server
	repo     *mocks.MockBookingRepository
	garages  *mocks.MockBookingGarageReader
	jobs     *mocks.MockBookingJobs
	custs    *mocks.MockBookingCustomers
	audit    *mocks.MockBookingAuditLogger
	events   *mocks.MockBookingEventPublisher
	photos   *mocks.MockBookingPhotos
	docs     *mocks.MockBookingDocumentCreator
	visits   *mocks.MockBookingVisitStatusReader
	staff    *mocks.MockBookingTechnicians
}

func newEnv(t *testing.T) *env {
	t.Helper()

	e := &env{
		repo: mocks.NewMockBookingRepository(t), garages: mocks.NewMockBookingGarageReader(t), jobs: mocks.NewMockBookingJobs(t),
		custs: mocks.NewMockBookingCustomers(t), audit: mocks.NewMockBookingAuditLogger(t),
		events: mocks.NewMockBookingEventPublisher(t), photos: mocks.NewMockBookingPhotos(t),
		docs: mocks.NewMockBookingDocumentCreator(t), visits: mocks.NewMockBookingVisitStatusReader(t),
		staff: mocks.NewMockBookingTechnicians(t),
	}
	// The garage has no bay unless a test says so (Release 14.3).
	e.repo.EXPECT().ActiveBays(mock.Anything, garageID, mock.Anything).Return(nil, nil).Maybe()
	e.garages.EXPECT().Timezone(mock.Anything, garageID).Return(zoneName, nil).Maybe()
	e.audit.EXPECT().Record(mock.Anything, mock.Anything).Return(nil).Maybe()
	e.events.EXPECT().Publish(mock.Anything, mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil).Maybe()
	e.custs.EXPECT().InactiveIDs(mock.Anything, garageID, mock.Anything).Return(map[string]bool{}, nil).Maybe()
	e.photos.EXPECT().IDs(mock.Anything, garageID, mock.Anything).Return(nil, nil).Maybe()

	uc := usecase.New(usecase.Deps{
		Repo: e.repo, Garages: e.garages, Customers: e.custs, Jobs: e.jobs, Audit: e.audit, Events: e.events, Photos: e.photos,
		Documents: e.docs, Visits: e.visits, Technicians: e.staff, ManageKey: []byte("0123456789abcdef0123456789abcdef"), Now: func() time.Time { return now },
	})
	e.uc, e.settings, e.srv = uc, handler.NewSettingsServer(uc), handler.NewServer(uc)

	return e
}

func signedIn(t *testing.T) context.Context {
	t.Helper()

	claims := &auth.Claims{}
	claims.Subject = actorID

	return middleware.WithClaims(t.Context(), claims)
}

func requireCode(t *testing.T, err error, code codes.Code) {
	t.Helper()

	require.Error(t, err)
	assert.Equal(t, code, status.Code(err))
}

func shop() domain.Settings {
	s := domain.DefaultSettings(garageID)
	day := []domain.TimeRange{{Start: 8 * 60, End: 12 * 60}, {Start: 13*60 + 30, End: 17*60 + 30}}
	s.WorkingHours = domain.WorkingHours{time.Monday: day, time.Tuesday: day, time.Wednesday: day, time.Thursday: day, time.Friday: day}
	s.Slug = "qa-gara"

	return s
}

func stored(status domain.Status) *domain.Booking {
	b := domain.NewStaffBooking(bookingID, garageID, at(1, 10, 0), at(1, 11, 0), now.Add(-time.Hour))
	b.Status = status
	email, plate := "an@example.test", "51A-111.11"
	b.CustomerID, b.VehicleID, b.ContactEmail = &email, &plate, &email
	b.ContactName, b.VehiclePlate, b.JobIDs = "An", plate, []string{jobID}

	return b
}

func TestPoliciesDeclareThePermissionAndTheFeature(t *testing.T) {
	t.Parallel()

	settings := handler.SettingsPolicies()
	staff := handler.Policies()

	assert.Len(t, settings, 6)
	assert.Len(t, staff, 14)

	for method, p := range middleware.Merge(settings, staff) {
		require.NotNil(t, p.Garage, method)
		assert.Equal(t, feature.Booking, p.Feature, "%s is part of the booking plan feature", method)
	}

	for method, p := range staff {
		assert.True(t, p.RetryTransaction, "%s is run again once on a moved booking or a lost deadlock", method)
	}

	for method, p := range settings {
		assert.False(t, p.RetryTransaction, "%s is not part of the booking service", method)
	}

	assert.Equal(t, access.Member(), *settings[bookingv1.BookingSettingsService_GetBookingSettings_FullMethodName].Garage, "any member reads the settings")
	assert.Equal(t, access.Member(), *settings[bookingv1.BookingSettingsService_ListBlockedPeriods_FullMethodName].Garage)

	for _, name := range []string{
		bookingv1.BookingSettingsService_UpdateBookingSettings_FullMethodName, bookingv1.BookingSettingsService_CreateBlockedPeriod_FullMethodName,
		bookingv1.BookingSettingsService_UpdateBlockedPeriod_FullMethodName, bookingv1.BookingSettingsService_DeleteBlockedPeriod_FullMethodName,
	} {
		assert.Equal(t, access.Requires(access.GarageWrite), *settings[name].Garage, name)
	}

	for _, name := range []string{
		bookingv1.BookingService_ListBookingSlots_FullMethodName, bookingv1.BookingService_ListBookings_FullMethodName,
		bookingv1.BookingService_GetBooking_FullMethodName, bookingv1.BookingService_ListBookableJobs_FullMethodName,
		bookingv1.BookingService_GetBookingByDocument_FullMethodName,
	} {
		assert.Equal(t, access.Requires(access.BookingRead), *staff[name].Garage, name)
		assert.False(t, staff[name].Idempotent, name)
	}

	for _, name := range []string{
		bookingv1.BookingService_CreateBooking_FullMethodName, bookingv1.BookingService_ConfirmBooking_FullMethodName,
		bookingv1.BookingService_RejectBooking_FullMethodName, bookingv1.BookingService_MarkBookingArrived_FullMethodName,
		bookingv1.BookingService_MarkBookingNoShow_FullMethodName, bookingv1.BookingService_RescheduleBooking_FullMethodName,
		bookingv1.BookingService_CancelBooking_FullMethodName, bookingv1.BookingService_ConvertBooking_FullMethodName,
		bookingv1.BookingService_MoveBooking_FullMethodName,
	} {
		assert.Equal(t, access.Requires(access.BookingWrite), *staff[name].Garage, name)
	}

	assert.True(t, staff[bookingv1.BookingService_CreateBooking_FullMethodName].Idempotent, "a manual booking takes an Idempotency-Key")
	assert.True(t, staff[bookingv1.BookingService_ConvertBooking_FullMethodName].Idempotent, "a conversion takes an Idempotency-Key")
	assert.False(t, staff[bookingv1.BookingService_ConfirmBooking_FullMethodName].Idempotent)
}

func fullSettings() *bookingv1.BookingSettings {
	yes, no, lead, window := true, false, int32(90), int32(60)

	return &bookingv1.BookingSettings{
		Enabled: &yes, Slug: "Qa-Gara", SlotMinutes: 60, CapacityPerSlot: 2, MinLeadMinutes: &lead, MaxAdvanceDays: 30,
		CancelWindowMinutes: &window, AutoConfirm: &no, ManualAfterNoShows: &no,
		WorkingHours: []*bookingv1.WorkingDay{
			{Weekday: bookingv1.Weekday_WEEKDAY_SUNDAY, Ranges: []*bookingv1.TimeRange{{Start: "09:00", End: "11:00"}}},
			{Weekday: bookingv1.Weekday_WEEKDAY_MONDAY, Ranges: []*bookingv1.TimeRange{{Start: "13:30", End: "17:30"}, {Start: "08:00", End: "12:00"}}},
		},
	}
}

func TestSettingsRoundTrip(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	e.repo.EXPECT().GetSettings(mock.Anything, garageID).Return(domain.DefaultSettings(garageID), nil)

	var saved domain.Settings

	e.repo.EXPECT().SaveSettings(mock.Anything, mock.Anything).RunAndReturn(
		func(_ context.Context, s domain.Settings) error { saved = s; return nil })

	got, err := e.settings.UpdateBookingSettings(signedIn(t), &bookingv1.UpdateBookingSettingsRequest{GarageId: garageID, Settings: fullSettings()})
	require.NoError(t, err)

	assert.Equal(t, "qa-gara", got.GetSlug())
	assert.Equal(t, zoneName, got.GetTimezone())
	assert.True(t, got.GetEnabled())
	assert.EqualValues(t, 90, got.GetMinLeadMinutes())
	assert.False(t, got.GetAutoConfirm())
	require.Len(t, got.GetWorkingHours(), 2)
	assert.Equal(t, bookingv1.Weekday_WEEKDAY_MONDAY, got.GetWorkingHours()[0].GetWeekday(), "Monday first")
	assert.Equal(t, "08:00", got.GetWorkingHours()[0].GetRanges()[0].GetStart(), "ranges sorted")
	assert.Equal(t, "13:30", got.GetWorkingHours()[0].GetRanges()[1].GetStart())
	assert.Equal(t, bookingv1.Weekday_WEEKDAY_SUNDAY, got.GetWorkingHours()[1].GetWeekday())
	assert.Equal(t, 60, saved.SlotMinutes)

	e = newEnv(t)
	e.repo.EXPECT().GetSettings(mock.Anything, garageID).Return(saved, nil)

	read, err := e.settings.GetBookingSettings(signedIn(t), &bookingv1.GetBookingSettingsRequest{GarageId: garageID})
	require.NoError(t, err)
	assert.Equal(t, got.GetWorkingHours(), read.GetWorkingHours())

	e = newEnv(t)
	e.repo.EXPECT().GetSettings(mock.Anything, garageID).Return(domain.Settings{}, errBoom)
	_, err = e.settings.GetBookingSettings(signedIn(t), &bookingv1.GetBookingSettingsRequest{GarageId: garageID})
	requireCode(t, err, codes.Internal)
}

func TestUpdateSettingsRefusals(t *testing.T) {
	t.Parallel()

	for name, mutate := range map[string]func(*bookingv1.BookingSettings){
		"an unknown weekday": func(s *bookingv1.BookingSettings) {
			s.WorkingHours = []*bookingv1.WorkingDay{{Weekday: bookingv1.Weekday_WEEKDAY_UNSPECIFIED}}
		},
		"a weekday listed twice": func(s *bookingv1.BookingSettings) {
			s.WorkingHours = []*bookingv1.WorkingDay{{Weekday: bookingv1.Weekday_WEEKDAY_MONDAY}, {Weekday: bookingv1.Weekday_WEEKDAY_MONDAY}}
		},
		"a bad start": func(s *bookingv1.BookingSettings) {
			s.WorkingHours[0].Ranges[0].Start = "9"
		},
		"a bad end": func(s *bookingv1.BookingSettings) {
			s.WorkingHours[0].Ranges[0].End = "later"
		},
		"a missing switch": func(s *bookingv1.BookingSettings) { s.Enabled = nil },
		"a slot too short": func(s *bookingv1.BookingSettings) { s.SlotMinutes = 5 },
	} {
		e := newEnv(t)
		in := fullSettings()
		mutate(in)

		_, err := e.settings.UpdateBookingSettings(signedIn(t), &bookingv1.UpdateBookingSettingsRequest{GarageId: garageID, Settings: in})
		requireCode(t, err, codes.InvalidArgument)
		assert.NotEmpty(t, name)
	}

	e := newEnv(t)
	_, err := e.settings.UpdateBookingSettings(signedIn(t), &bookingv1.UpdateBookingSettingsRequest{GarageId: garageID})
	requireCode(t, err, codes.InvalidArgument)
}

func TestBlockedPeriodRPCs(t *testing.T) {
	t.Parallel()

	period := &domain.BlockedPeriod{ID: periodID, GarageID: garageID, StartsAt: at(10, 0, 0), EndsAt: at(11, 0, 0), Reason: "Closed", CreatedAt: now, UpdatedAt: now}

	e := newEnv(t)
	e.repo.EXPECT().ListBlocked(mock.Anything, garageID, mock.Anything).Return([]domain.BlockedPeriod{*period}, nil)
	list, err := e.settings.ListBlockedPeriods(signedIn(t), &bookingv1.ListBlockedPeriodsRequest{GarageId: garageID})
	require.NoError(t, err)
	require.Len(t, list.GetData(), 1)
	assert.Equal(t, "Closed", list.GetData()[0].GetReason())
	assert.Equal(t, periodID, list.GetData()[0].GetId())

	e = newEnv(t)
	e.repo.EXPECT().ListBlocked(mock.Anything, garageID, mock.Anything).Return(nil, errBoom)
	_, err = e.settings.ListBlockedPeriods(signedIn(t), &bookingv1.ListBlockedPeriodsRequest{GarageId: garageID, IncludePast: true})
	requireCode(t, err, codes.Internal)

	in := &bookingv1.BlockedPeriod{StartsAt: timestamppb.New(at(10, 0, 0)), EndsAt: timestamppb.New(at(11, 0, 0)), Reason: "Closed"}

	e = newEnv(t)
	e.repo.EXPECT().CreateBlocked(mock.Anything, mock.Anything).RunAndReturn(
		func(_ context.Context, p *domain.BlockedPeriod) error { p.ID = periodID; return nil })
	created, err := e.settings.CreateBlockedPeriod(signedIn(t), &bookingv1.CreateBlockedPeriodRequest{GarageId: garageID, Period: in})
	require.NoError(t, err)
	assert.Equal(t, periodID, created.GetId())

	e = newEnv(t)
	_, err = e.settings.CreateBlockedPeriod(signedIn(t), &bookingv1.CreateBlockedPeriodRequest{GarageId: garageID, Period: &bookingv1.BlockedPeriod{}})
	requireCode(t, err, codes.InvalidArgument)

	e = newEnv(t)
	e.repo.EXPECT().FindBlocked(mock.Anything, garageID, periodID).Return(period, nil)
	e.repo.EXPECT().UpdateBlocked(mock.Anything, mock.Anything).Return(nil)
	updated, err := e.settings.UpdateBlockedPeriod(signedIn(t), &bookingv1.UpdateBlockedPeriodRequest{
		GarageId: garageID, PeriodId: periodID, Period: &bookingv1.BlockedPeriod{Reason: "Holiday"},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"reason"}},
	})
	require.NoError(t, err)
	assert.Equal(t, "Holiday", updated.GetReason())
	assert.True(t, updated.GetStartsAt().AsTime().Equal(at(10, 0, 0)), "only the reason changed")

	e = newEnv(t)
	e.repo.EXPECT().FindBlocked(mock.Anything, garageID, periodID).Return(period, nil)
	e.repo.EXPECT().UpdateBlocked(mock.Anything, mock.Anything).Return(nil)
	_, err = e.settings.UpdateBlockedPeriod(signedIn(t), &bookingv1.UpdateBlockedPeriodRequest{
		GarageId: garageID, PeriodId: periodID,
		Period: &bookingv1.BlockedPeriod{StartsAt: timestamppb.New(at(12, 0, 0)), EndsAt: timestamppb.New(at(13, 0, 0)), Reason: "x"},
	})
	require.NoError(t, err, "no mask: every field")

	e = newEnv(t)
	_, err = e.settings.UpdateBlockedPeriod(signedIn(t), &bookingv1.UpdateBlockedPeriodRequest{
		GarageId: garageID, PeriodId: periodID, Period: &bookingv1.BlockedPeriod{}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"id"}},
	})
	requireCode(t, err, codes.InvalidArgument)

	e = newEnv(t)
	e.repo.EXPECT().FindBlocked(mock.Anything, garageID, periodID).Return(period, nil)
	e.repo.EXPECT().DeleteBlocked(mock.Anything, garageID, periodID).Return(nil)
	_, err = e.settings.DeleteBlockedPeriod(signedIn(t), &bookingv1.DeleteBlockedPeriodRequest{GarageId: garageID, PeriodId: periodID})
	require.NoError(t, err)

	e = newEnv(t)
	e.repo.EXPECT().FindBlocked(mock.Anything, garageID, periodID).Return(nil, domain.ErrBlockedNotFound)
	_, err = e.settings.DeleteBlockedPeriod(signedIn(t), &bookingv1.DeleteBlockedPeriodRequest{GarageId: garageID, PeriodId: periodID})
	requireCode(t, err, codes.NotFound)
}

func TestSlotsAndCalendar(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	e.repo.EXPECT().GetSettings(mock.Anything, garageID).Return(shop(), nil)
	e.repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil)
	e.repo.EXPECT().HeldIntervals(mock.Anything, garageID, mock.Anything, mock.Anything, mock.Anything, "").Return(
		[]domain.Held{{StartsAt: at(1, 10, 0), EndsAt: at(1, 11, 0)}}, nil)

	slots, err := e.srv.ListBookingSlots(signedIn(t), &bookingv1.ListBookingSlotsRequest{GarageId: garageID, From: "2026-12-03", To: "2026-12-04"})
	require.NoError(t, err)
	require.Len(t, slots.GetData(), 8)
	assert.EqualValues(t, 2, slots.GetData()[0].GetCapacity())
	assert.EqualValues(t, 1, slots.GetData()[2].GetTaken())
	assert.Equal(t, zoneName, slots.GetTimezone())

	e = newEnv(t)
	_, err = e.srv.ListBookingSlots(signedIn(t), &bookingv1.ListBookingSlotsRequest{GarageId: garageID, From: "x", To: "y"})
	requireCode(t, err, codes.InvalidArgument)

	e = newEnv(t)
	e.repo.EXPECT().GetSettings(mock.Anything, garageID).Return(shop(), nil)
	e.repo.EXPECT().ListBookings(mock.Anything, garageID, mock.Anything, mock.Anything, domain.StatusRequested).Return(
		[]*domain.Booking{stored(domain.StatusRequested)}, nil)

	cal, err := e.srv.ListBookings(signedIn(t), &bookingv1.ListBookingsRequest{
		GarageId: garageID, From: "2026-12-03", To: "2026-12-10", Status: bookingv1.BookingStatus_BOOKING_STATUS_REQUESTED,
	})
	require.NoError(t, err)
	require.Len(t, cal.GetData(), 1)

	b := cal.GetData()[0]
	assert.Equal(t, bookingv1.BookingStatus_BOOKING_STATUS_REQUESTED, b.GetStatus())
	assert.Equal(t, bookingv1.BookingSource_BOOKING_SOURCE_STAFF, b.GetSource())
	assert.Equal(t, "an@example.test", b.GetContactEmail())
	assert.Equal(t, "email", b.GetReminderChannel())
	assert.Equal(t, []string{jobID}, b.GetJobIds())
	assert.False(t, b.GetOutsideWorkingHours())
	assert.Equal(t, zoneName, cal.GetTimezone())

	e = newEnv(t)
	_, err = e.srv.ListBookings(signedIn(t), &bookingv1.ListBookingsRequest{GarageId: garageID, From: "2026-12-03", To: "2026-12-10", Status: 99})
	requireCode(t, err, codes.InvalidArgument)

	e = newEnv(t)
	e.repo.EXPECT().GetSettings(mock.Anything, garageID).Return(shop(), nil)
	e.repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(stored(domain.StatusConfirmed), nil)
	got, err := e.srv.GetBooking(signedIn(t), &bookingv1.GetBookingRequest{GarageId: garageID, BookingId: bookingID})
	require.NoError(t, err)
	assert.Equal(t, bookingID, got.GetId())

	e = newEnv(t)
	e.repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(nil, domain.ErrBookingNotFound)
	_, err = e.srv.GetBooking(signedIn(t), &bookingv1.GetBookingRequest{GarageId: garageID, BookingId: bookingID})
	requireCode(t, err, codes.NotFound)
}

func TestCreateBookingRPC(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	e.repo.EXPECT().GetSettings(mock.Anything, garageID).Return(shop(), nil)
	e.jobs.EXPECT().CheckActive(mock.Anything, garageID, []string{jobID}).Return(nil)
	e.repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
	e.repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil)
	e.repo.EXPECT().HeldIntervals(mock.Anything, garageID, mock.Anything, mock.Anything, mock.Anything, "").Return(nil, nil)
	e.custs.EXPECT().Vehicle(mock.Anything, garageID, vehicleID).Return(usecase.VehicleView{ID: vehicleID, CustomerID: customerID, Plate: "51A", Active: true}, nil)
	e.custs.EXPECT().Customer(mock.Anything, garageID, customerID).Return(usecase.CustomerView{ID: customerID, Name: "An", Active: true}, nil)
	e.repo.EXPECT().CreateBooking(mock.Anything, mock.Anything).Return(nil)

	got, err := e.srv.CreateBooking(signedIn(t), &bookingv1.CreateBookingRequest{
		GarageId: garageID, CustomerId: customerID, VehicleId: vehicleID, JobIds: []string{jobID}, StartsAt: timestamppb.New(at(1, 10, 0)),
		Contact: &bookingv1.BookingContact{},
	})
	require.NoError(t, err)
	assert.Equal(t, bookingv1.BookingStatus_BOOKING_STATUS_CONFIRMED, got.GetStatus())
	assert.Equal(t, "none", got.GetReminderChannel(), "no e-mail address")

	e = newEnv(t)
	_, err = e.srv.CreateBooking(signedIn(t), &bookingv1.CreateBookingRequest{GarageId: garageID})
	requireCode(t, err, codes.InvalidArgument)
}

func TestActionRPCs(t *testing.T) {
	t.Parallel()

	arrange := func(t *testing.T, from domain.Status, expected func(*mocks.MockBookingRepository)) *env {
		t.Helper()

		e := newEnv(t)
		e.repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(from), nil)
		e.repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil)
		e.repo.EXPECT().GetSettings(mock.Anything, garageID).Return(shop(), nil)
		e.custs.EXPECT().Customer(mock.Anything, garageID, mock.Anything).Return(usecase.CustomerView{Active: true}, nil).Maybe()

		if expected != nil {
			expected(e.repo)
		}

		return e
	}

	e := arrange(t, domain.StatusRequested, nil)
	got, err := e.srv.ConfirmBooking(signedIn(t), &bookingv1.ConfirmBookingRequest{GarageId: garageID, BookingId: bookingID})
	require.NoError(t, err)
	assert.Equal(t, bookingv1.BookingStatus_BOOKING_STATUS_CONFIRMED, got.GetStatus())
	assert.NotNil(t, got.GetConfirmedAt())

	e = arrange(t, domain.StatusRequested, nil)
	got, err = e.srv.RejectBooking(signedIn(t), &bookingv1.RejectBookingRequest{GarageId: garageID, BookingId: bookingID, Reason: "No technician"})
	require.NoError(t, err)
	assert.Equal(t, "No technician", got.GetStatusReason())

	e = arrange(t, domain.StatusConfirmed, nil)
	got, err = e.srv.MarkBookingArrived(signedIn(t), &bookingv1.MarkBookingArrivedRequest{GarageId: garageID, BookingId: bookingID})
	require.NoError(t, err)
	assert.NotNil(t, got.GetArrivedAt())

	e = arrange(t, domain.StatusConfirmed, nil)
	got, err = e.srv.CancelBooking(signedIn(t), &bookingv1.CancelBookingRequest{GarageId: garageID, BookingId: bookingID, Reason: "Called"})
	require.NoError(t, err)
	assert.Equal(t, "staff", got.GetCancelledBy())

	e = newEnv(t)
	e.repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(domain.StatusConfirmed), nil)
	_, err = e.srv.MarkBookingNoShow(signedIn(t), &bookingv1.MarkBookingNoShowRequest{GarageId: garageID, BookingId: bookingID})
	requireCode(t, err, codes.FailedPrecondition)

	e = newEnv(t)
	e.repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(domain.StatusArrived), nil)
	_, err = e.srv.ConfirmBooking(signedIn(t), &bookingv1.ConfirmBookingRequest{GarageId: garageID, BookingId: bookingID})
	requireCode(t, err, codes.FailedPrecondition)

	e = newEnv(t)
	e.repo.EXPECT().GetSettings(mock.Anything, garageID).Return(shop(), nil)
	e.repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(stored(domain.StatusConfirmed), nil)
	e.repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
	e.repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(domain.StatusConfirmed), nil)
	e.repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil)
	e.repo.EXPECT().HeldIntervals(mock.Anything, garageID, mock.Anything, mock.Anything, mock.Anything, bookingID).Return(nil, nil)
	e.repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil)
	got, err = e.srv.RescheduleBooking(signedIn(t), &bookingv1.RescheduleBookingRequest{
		GarageId: garageID, BookingId: bookingID, StartsAt: timestamppb.New(at(1, 14, 30)),
	})
	require.NoError(t, err)
	assert.True(t, got.GetStartsAt().AsTime().Equal(at(1, 14, 30)))
	assert.NotNil(t, got.GetRescheduledAt())
}

func TestOutsideWorkingHoursIsFlagged(t *testing.T) {
	t.Parallel()

	late := stored(domain.StatusConfirmed)
	late.StartsAt, late.EndsAt = at(1, 17, 0), at(1, 18, 0)

	e := newEnv(t)
	e.repo.EXPECT().GetSettings(mock.Anything, garageID).Return(shop(), nil)
	e.repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(late, nil)

	got, err := e.srv.GetBooking(signedIn(t), &bookingv1.GetBookingRequest{GarageId: garageID, BookingId: bookingID})
	require.NoError(t, err)
	assert.True(t, got.GetOutsideWorkingHours())
}
