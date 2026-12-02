package booking_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	bookingv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/booking/v1"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/viettechno/vietgara-backend/testing/blackbox/fixture"
	"github.com/viettechno/vietgara-backend/testing/blackbox/timeshift"
)

const (
	requested = bookingv1.BookingStatus_BOOKING_STATUS_REQUESTED
	confirmed = bookingv1.BookingStatus_BOOKING_STATUS_CONFIRMED
	arrived   = bookingv1.BookingStatus_BOOKING_STATUS_ARRIVED
	rejected  = bookingv1.BookingStatus_BOOKING_STATUS_REJECTED
	cancelled = bookingv1.BookingStatus_BOOKING_STATUS_CANCELLED
)

// waiting makes a booking that waits for staff. The public page makes such a
// booking from Release 14.1; until then a staff booking, which starts
// confirmed, is moved to requested by setup.
func (k *kit) waiting(t *testing.T, start time.Time) *bookingv1.Booking {
	t.Helper()

	b := k.mustBook(t, start)
	timeshift.BookingRequested(t, b.GetId())

	got, err := k.Owner.API.GetBooking(t.Context(), k.GarageID, b.GetId())
	require.NoError(t, err)
	require.Equal(t, requested, got.GetStatus())

	return got
}

// Scenario: E2E-BKG-006: staff confirm, reject (with a reason) and mark a
// booking arrived on the calendar; an action that does not fit the booking's
// status is refused with BOOKING_INVALID_TRANSITION and changes nothing.
func TestConfirmRejectAndMarkArrived(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg006")
	api := k.Owner.API
	day := workingDay(0)

	reqA, reqB := k.waiting(t, at(day, 8, 0)), k.waiting(t, at(day, 9, 0))
	confC := k.mustBook(t, at(day, 10, 0))

	got, err := api.ConfirmBooking(ctx, k.GarageID, reqA.GetId())
	require.NoError(t, err)
	assert.Equal(t, confirmed, got.GetStatus())
	assert.NotNil(t, got.GetConfirmedAt())

	_, err = api.RejectBooking(ctx, k.GarageID, reqB.GetId(), "  ")
	fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "VALIDATION_ERROR")

	got, err = api.RejectBooking(ctx, k.GarageID, reqB.GetId(), "No technician that day")
	require.NoError(t, err)
	assert.Equal(t, rejected, got.GetStatus())
	assert.Equal(t, "No technician that day", got.GetStatusReason())

	got, err = api.MarkBookingArrived(ctx, k.GarageID, confC.GetId())
	require.NoError(t, err)
	assert.Equal(t, arrived, got.GetStatus())
	assert.NotNil(t, got.GetArrivedAt())

	// Each of these does not fit the status the booking is in.
	for name, call := range map[string]func() error{
		"arrive a rejected booking":   func() error { _, err := api.MarkBookingArrived(ctx, k.GarageID, reqB.GetId()); return err },
		"confirm a rejected booking":  func() error { _, err := api.ConfirmBooking(ctx, k.GarageID, reqB.GetId()); return err },
		"confirm a confirmed booking": func() error { _, err := api.ConfirmBooking(ctx, k.GarageID, reqA.GetId()); return err },
		"reject a confirmed booking":  func() error { _, err := api.RejectBooking(ctx, k.GarageID, reqA.GetId(), "late"); return err },
		"confirm an arrived booking":  func() error { _, err := api.ConfirmBooking(ctx, k.GarageID, confC.GetId()); return err },
		"cancel an arrived booking":   func() error { _, err := api.CancelBooking(ctx, k.GarageID, confC.GetId(), ""); return err },
		"cancel a rejected booking":   func() error { _, err := api.CancelBooking(ctx, k.GarageID, reqB.GetId(), ""); return err },
		"move an arrived booking": func() error {
			_, err := api.RescheduleBooking(ctx, k.GarageID, confC.GetId(), &bookingv1.RescheduleBookingRequest{StartsAt: timestamppb.New(at(day, 11, 0))})
			return err
		},
	} {
		fixture.RequireAPIError(t, call(), http.StatusConflict, "BOOKING_INVALID_TRANSITION")
		assert.NotEmpty(t, name)
	}

	for id, want := range map[string]bookingv1.BookingStatus{reqA.GetId(): confirmed, reqB.GetId(): rejected, confC.GetId(): arrived} {
		unchanged, err := api.GetBooking(ctx, k.GarageID, id)
		require.NoError(t, err)
		assert.Equal(t, want, unchanged.GetStatus(), "a refused action changes nothing")
	}

	// A rejected booking gives its place back.
	assert.EqualValues(t, 0, k.slotAt(t, at(day, 9, 0)).GetTaken())
	assert.EqualValues(t, 1, k.slotAt(t, at(day, 8, 0)).GetTaken())

	_, err = api.ConfirmBooking(ctx, k.GarageID, "00000000-0000-0000-0000-000000000000")
	fixture.RequireAPIError(t, err, http.StatusNotFound, "")
}

// Scenario: E2E-BKG-006 (partial): staff cancel and move a booking until it
// arrives; the status is kept by a move, a cancelled booking gives its place
// back, and a move into a full slot is refused unless staff overbook.
func TestStaffCancelAndRescheduleUntilArrival(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg006-staff")
	api := k.Owner.API
	day := workingDay(0)

	first, second := k.mustBook(t, at(day, 10, 0)), k.mustBook(t, at(day, 10, 0))
	req := k.waiting(t, at(day, 9, 0))

	// A move keeps the status and sets the time of the move.
	moved, err := api.RescheduleBooking(ctx, k.GarageID, req.GetId(), &bookingv1.RescheduleBookingRequest{StartsAt: timestamppb.New(at(day, 14, 30))})
	require.NoError(t, err)
	assert.Equal(t, requested, moved.GetStatus(), "a requested booking stays requested")
	assert.True(t, moved.GetStartsAt().AsTime().Equal(at(day, 14, 30)))
	assert.True(t, moved.GetEndsAt().AsTime().Equal(at(day, 15, 30)))
	assert.NotNil(t, moved.GetRescheduledAt())
	assert.Zero(t, k.slotAt(t, at(day, 9, 0)).GetTaken(), "its old place is free")
	assert.EqualValues(t, 1, k.slotAt(t, at(day, 14, 30)).GetTaken())

	// A booking moved within its own slot does not count against itself.
	same, err := api.RescheduleBooking(ctx, k.GarageID, first.GetId(), &bookingv1.RescheduleBookingRequest{StartsAt: timestamppb.New(at(day, 10, 0))})
	require.NoError(t, err)
	assert.Equal(t, confirmed, same.GetStatus())

	_, err = api.RescheduleBooking(ctx, k.GarageID, first.GetId(), &bookingv1.RescheduleBookingRequest{StartsAt: timestamppb.New(at(day, 10, 15))})
	fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "VALIDATION_ERROR")

	// Into the full 10:00 slot: refused, then allowed with the overbook choice.
	_, err = api.RescheduleBooking(ctx, k.GarageID, moved.GetId(), &bookingv1.RescheduleBookingRequest{StartsAt: timestamppb.New(at(day, 10, 0))})
	fixture.RequireAPIError(t, err, http.StatusConflict, "BOOKING_SLOT_FULL")

	over, err := api.RescheduleBooking(ctx, k.GarageID, moved.GetId(), &bookingv1.RescheduleBookingRequest{
		StartsAt: timestamppb.New(at(day, 10, 0)), Overbook: true,
	})
	require.NoError(t, err)
	assert.EqualValues(t, 3, k.slotAt(t, at(day, 10, 0)).GetTaken())
	assert.Equal(t, requested, over.GetStatus())

	// Cancelling gives the place back, whoever held it.
	gone, err := api.CancelBooking(ctx, k.GarageID, second.GetId(), "The customer called")
	require.NoError(t, err)
	assert.Equal(t, cancelled, gone.GetStatus())
	assert.Equal(t, "staff", gone.GetCancelledBy())
	assert.Equal(t, "The customer called", gone.GetStatusReason())
	assert.EqualValues(t, 2, k.slotAt(t, at(day, 10, 0)).GetTaken())

	_, err = api.RescheduleBooking(ctx, k.GarageID, second.GetId(), &bookingv1.RescheduleBookingRequest{StartsAt: timestamppb.New(at(day, 11, 0))})
	fixture.RequireAPIError(t, err, http.StatusConflict, "BOOKING_INVALID_TRANSITION")

	cancelledOnly, err := api.ListBookings(ctx, k.GarageID, dateOf(day), next(day), cancelled)
	require.NoError(t, err)
	require.Len(t, cancelledOnly.GetData(), 1)
	assert.Equal(t, second.GetId(), cancelledOnly.GetData()[0].GetId())
}

// Scenario: E2E-BKG-033 (partial): a booking is marked a no-show only after its
// start. The two no-shows that make the next booking wait for manual
// confirmation are Release 14.2.
func TestNoShowOnlyAfterTheStart(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg033")
	api := k.Owner.API
	booking := k.mustBook(t, at(workingDay(0), 10, 0))

	_, err := api.MarkBookingNoShow(ctx, k.GarageID, booking.GetId())
	fixture.RequireAPIError(t, err, http.StatusConflict, "BOOKING_INVALID_TRANSITION")

	timeshift.BookingStartedAgo(t, booking.GetId())

	got, err := api.MarkBookingNoShow(ctx, k.GarageID, booking.GetId())
	require.NoError(t, err)
	assert.Equal(t, bookingv1.BookingStatus_BOOKING_STATUS_NO_SHOW, got.GetStatus())

	_, err = api.MarkBookingArrived(ctx, k.GarageID, booking.GetId())
	fixture.RequireAPIError(t, err, http.StatusConflict, "BOOKING_INVALID_TRANSITION")
}

// Scenario: E2E-BKG-007: the calendar lists the bookings of a range in time
// order, filters by status, and refuses a range of more than 62 days.
func TestCalendarRangesAndStatusFilter(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg007")
	api := k.Owner.API
	d1, d2 := workingDay(0), workingDay(2)
	month := workingDay(20)

	late := k.mustBook(t, at(d1, 15, 30))
	early := k.mustBook(t, at(d1, 8, 0))
	waitingBooking := k.waiting(t, at(d2, 10, 0))
	far := k.mustBook(t, at(month, 9, 0))

	ids := func(res *bookingv1.ListBookingsResponse) []string {
		out := make([]string, len(res.GetData()))
		for i, b := range res.GetData() {
			out[i] = b.GetId()
		}

		return out
	}

	// Day view.
	res, err := api.ListBookings(ctx, k.GarageID, dateOf(d1), next(d1), bookingv1.BookingStatus_BOOKING_STATUS_UNSPECIFIED)
	require.NoError(t, err)
	assert.Equal(t, []string{early.GetId(), late.GetId()}, ids(res), "in time order")
	assert.Equal(t, "Asia/Ho_Chi_Minh", res.GetTimezone())

	// Week view and month view.
	res, err = api.ListBookings(ctx, k.GarageID, dateOf(d1), dateOf(d1.AddDate(0, 0, 7)), bookingv1.BookingStatus_BOOKING_STATUS_UNSPECIFIED)
	require.NoError(t, err)
	assert.Equal(t, []string{early.GetId(), late.GetId(), waitingBooking.GetId()}, ids(res))

	res, err = api.ListBookings(ctx, k.GarageID, dateOf(d1), dateOf(d1.AddDate(0, 0, 31)), bookingv1.BookingStatus_BOOKING_STATUS_UNSPECIFIED)
	require.NoError(t, err)
	assert.Equal(t, []string{early.GetId(), late.GetId(), waitingBooking.GetId(), far.GetId()}, ids(res))

	// The status filter, then no filter again.
	res, err = api.ListBookings(ctx, k.GarageID, dateOf(d1), dateOf(d1.AddDate(0, 0, 31)), requested)
	require.NoError(t, err)
	assert.Equal(t, []string{waitingBooking.GetId()}, ids(res))

	res, err = api.ListBookings(ctx, k.GarageID, dateOf(d1), dateOf(d1.AddDate(0, 0, 31)), confirmed)
	require.NoError(t, err)
	assert.Len(t, res.GetData(), 3)

	// 62 days are allowed, 63 are not.
	_, err = api.ListBookings(ctx, k.GarageID, dateOf(d1), dateOf(d1.AddDate(0, 0, 62)), bookingv1.BookingStatus_BOOKING_STATUS_UNSPECIFIED)
	require.NoError(t, err)

	_, err = api.ListBookings(ctx, k.GarageID, dateOf(d1), dateOf(d1.AddDate(0, 0, 63)), bookingv1.BookingStatus_BOOKING_STATUS_UNSPECIFIED)
	fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "VALIDATION_ERROR")

	_, err = api.ListBookings(ctx, k.GarageID, "soon", dateOf(d1), bookingv1.BookingStatus_BOOKING_STATUS_UNSPECIFIED)
	fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "VALIDATION_ERROR")

	one, err := api.GetBooking(ctx, k.GarageID, far.GetId())
	require.NoError(t, err)
	assert.True(t, one.GetStartsAt().AsTime().Equal(at(month, 9, 0)))

	_, err = api.GetBooking(ctx, k.GarageID, "not-an-id")
	fixture.RequireAPIError(t, err, http.StatusNotFound, "")
}
