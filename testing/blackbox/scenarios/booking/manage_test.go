package booking_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	bookingv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/booking/v1"
	tenantv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/tenant/v1"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/viettechno/vietgara-backend/testing/blackbox/client"
	"github.com/viettechno/vietgara-backend/testing/blackbox/fixture"
	"github.com/viettechno/vietgara-backend/testing/blackbox/timeshift"
)

// The subjects of the e-mails of Release 14.2: a visitor reads Vietnamese (the
// default of the public page), the owner of a kit reads English.
const (
	visitorMoved     = "đã được đổi giờ"
	visitorCancelled = "đã được huỷ"
	visitorReminder  = "Nhắc lịch hẹn tại"
	ownerMoved       = "Booking moved by the customer"
	ownerCancelled   = "A customer cancelled a booking"
)

// mailWith waits for an e-mail to the address whose subject has the fragment, and
// returns it.
func mailWith(t *testing.T, address, fragment string) *client.Message {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	msg, err := fixture.Mailpit(t).WaitForMatching(ctx, address, func(m *client.Message) bool { return strings.Contains(m.Subject, fragment) })
	require.NoError(t, err, "an e-mail about %q to %s", fragment, address)

	return msg
}

// mailsWith waits until n e-mails to the address have the fragment in their subject.
func mailsWith(t *testing.T, address, fragment string, n int) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	for {
		got, err := fixture.Mailpit(t).Count(ctx, address, fragment)
		require.NoError(t, err)

		if got >= n {
			return
		}

		select {
		case <-ctx.Done():
			t.Fatalf("%d e-mails about %q to %s were expected, %d arrived", n, fragment, address, got)
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// noMail checks that no e-mail with the fragment in its subject went to the address
// in the time the jobs and the outbox need.
func noMail(t *testing.T, address, fragment string) {
	t.Helper()

	time.Sleep(6 * time.Second)

	n, err := fixture.Mailpit(t).Count(t.Context(), address, fragment)
	require.NoError(t, err)
	assert.Zero(t, n, "no e-mail about %q should go to %s", fragment, address)
}

// confirmed is a visitor's booking, verified and confirmed by staff.
func (k *kit) confirmed(t *testing.T, v *visitor, start time.Time) (string, string) {
	t.Helper()

	id, verified := k.visit(t, v, start)

	_, err := k.Owner.API.ConfirmBooking(t.Context(), k.GarageID, id)
	require.NoError(t, err)

	return id, verified.GetManageToken()
}

// Scenario: E2E-BKG-031: a customer moves a booking with the manage link: it
// takes the new time, the garage is told, the customer gets the e-mail of the
// change, the old slot is free again, and a confirmed booking goes back to
// requested when the garage confirms by hand (D9).
func TestACustomerMovesABooking(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg031")
	v := newVisitor(t, "bkg031")
	from, to := at(workingDay(1), 10, 0), at(workingDay(2), 11, 0)

	id, token := k.confirmed(t, v, from)
	assert.EqualValues(t, 1, k.slotAt(t, from).GetTaken())

	moved, err := fixture.Anonymous(t).ReschedulePublicBooking(ctx, token, to)
	require.NoError(t, err)
	assert.Equal(t, bookingv1.BookingStatus_BOOKING_STATUS_REQUESTED, moved.GetStatus(), "it was confirmed, and the garage confirms by hand")
	assert.True(t, moved.GetStartsAt().AsTime().Equal(to))
	assert.True(t, moved.GetCanChange(), "still inside the time the customer can change it")
	assert.Equal(t, k.Slug, moved.GetGarage().GetSlug())

	got, err := k.Owner.API.GetBooking(ctx, k.GarageID, id)
	require.NoError(t, err)
	assert.Equal(t, bookingv1.BookingStatus_BOOKING_STATUS_REQUESTED, got.GetStatus())
	assert.True(t, got.GetStartsAt().AsTime().Equal(to))
	assert.NotNil(t, got.GetRescheduledAt())
	assert.Nil(t, got.GetReminderSentAt())

	assert.Zero(t, k.slotAt(t, from).GetTaken(), "the old slot is free again")
	assert.EqualValues(t, 1, k.slotAt(t, to).GetTaken())

	// The visitor gets the e-mail of the change, with the manage link, and the garage is told.
	msg := mailWith(t, v.Email, visitorMoved)
	assert.Contains(t, msg.Text, "/b/m#"+token)
	mailWith(t, k.Owner.Email, ownerMoved)

	// The same token still works on the new time, and a start that is no slot is refused.
	_, err = fixture.Anonymous(t).ReschedulePublicBooking(ctx, token, at(workingDay(2), 11, 15))
	fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "VALIDATION_ERROR")

	// A forged link is the unknown page.
	_, err = fixture.Anonymous(t).ReschedulePublicBooking(ctx, "forged", to)
	fixture.RequireAPIError(t, err, http.StatusNotFound, "BOOKING_PAGE_NOT_FOUND")
}

// Scenario: E2E-BKG-031 (partial): a garage that confirms by itself keeps the
// booking confirmed when the customer moves it, and the move of a full slot is
// refused.
func TestACustomerMoveStaysConfirmedUnderAutoConfirm(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg031-auto")

	settings := shopSettings(k.Slug)
	yes := true
	settings.AutoConfirm = &yes
	k.saveSettings(t, settings)

	v := newVisitor(t, "bkg031-auto")
	from, to := at(workingDay(1), 10, 0), at(workingDay(1), 14, 30)

	id, verified := k.visit(t, v, from)
	assert.Equal(t, bookingv1.BookingStatus_BOOKING_STATUS_CONFIRMED, verified.GetStatus())

	moved, err := fixture.Anonymous(t).ReschedulePublicBooking(ctx, verified.GetManageToken(), to)
	require.NoError(t, err)
	assert.Equal(t, bookingv1.BookingStatus_BOOKING_STATUS_CONFIRMED, moved.GetStatus(), "the garage confirms by itself (D9)")

	// A full slot is refused, and the booking stays where it was.
	k.mustBook(t, at(workingDay(1), 11, 0))
	k.mustBook(t, at(workingDay(1), 11, 0))

	_, err = fixture.Anonymous(t).ReschedulePublicBooking(ctx, verified.GetManageToken(), at(workingDay(1), 11, 0))
	fixture.RequireAPIError(t, err, http.StatusConflict, "BOOKING_SLOT_FULL")

	got, err := k.Owner.API.GetBooking(ctx, k.GarageID, id)
	require.NoError(t, err)
	assert.True(t, got.GetStartsAt().AsTime().Equal(to))

	// Staff move it too, and the status is kept.
	staff, err := k.Owner.API.RescheduleBooking(ctx, k.GarageID, id, &bookingv1.RescheduleBookingRequest{StartsAt: timestampOf(at(workingDay(2), 9, 0))})
	require.NoError(t, err)
	assert.Equal(t, bookingv1.BookingStatus_BOOKING_STATUS_CONFIRMED, staff.GetStatus(), "a staff move keeps the status")

	// The customer is told of a move by staff too, not only of their own (D32).
	mailsWith(t, v.Email, visitorMoved, 2)
}

// Scenario: E2E-BKG-032: the cancel window: a customer cancels before it, with
// the garage and the customer told; inside it the answer is
// BOOKING_CANCEL_WINDOW_CLOSED with the garage's phone, and staff can still cancel.
func TestTheCustomersCancelWindow(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg032")
	phone := "0901234567"

	_, err := k.Owner.API.UpdateGarage(ctx, k.GarageID, &tenantv1.Garage{Phone: &phone}, "phone")
	require.NoError(t, err)

	early, late := newVisitor(t, "bkg032.early"), newVisitor(t, "bkg032.late")
	earlyID, earlyToken := k.confirmed(t, early, at(workingDay(1), 9, 0))
	lateID, lateToken := k.confirmed(t, late, at(workingDay(1), 10, 0))

	// BH2: one starts in 5 hours, the other in 90 minutes (the window is 120).
	timeshift.BookingStartsIn(t, earlyID, 5*60)
	timeshift.BookingStartsIn(t, lateID, 90)

	cancelled, err := fixture.Anonymous(t).CancelPublicBooking(ctx, earlyToken, "Change of plans")
	require.NoError(t, err)
	assert.Equal(t, bookingv1.BookingStatus_BOOKING_STATUS_CANCELLED, cancelled.GetStatus())
	assert.True(t, cancelled.GetReadOnly())
	assert.False(t, cancelled.GetCanChange())

	got, err := k.Owner.API.GetBooking(ctx, k.GarageID, earlyID)
	require.NoError(t, err)
	assert.Equal(t, "customer", got.GetCancelledBy())
	assert.Equal(t, "Change of plans", got.GetStatusReason())

	mailWith(t, early.Email, visitorCancelled)
	mailWith(t, k.Owner.Email, ownerCancelled)

	// Inside the window: refused, with the garage's phone for the page to show.
	_, err = fixture.Anonymous(t).CancelPublicBooking(ctx, lateToken, "")
	fixture.RequireAPIError(t, err, http.StatusConflict, "BOOKING_CANCEL_WINDOW_CLOSED")

	apiErr := client.AsAPIError(err)
	require.NotEmpty(t, apiErr.Details)
	assert.Equal(t, "garagePhone", apiErr.Details[0].Field)
	assert.Equal(t, phone, apiErr.Details[0].Issue)

	_, err = fixture.Anonymous(t).ReschedulePublicBooking(ctx, lateToken, at(workingDay(2), 10, 0))
	fixture.RequireAPIError(t, err, http.StatusConflict, "BOOKING_CANCEL_WINDOW_CLOSED")

	view, err := fixture.Anonymous(t).GetPublicBooking(ctx, lateToken)
	require.NoError(t, err)
	assert.False(t, view.GetCanChange(), "the page says so before the customer tries")
	assert.Equal(t, phone, view.GetGarage().GetPhone())
	assert.Equal(t, k.Slug, view.GetGarage().GetSlug(), "the page reads the free starts of its slots endpoint")

	// Staff can always cancel, and the customer is told.
	staffCancelled, err := k.Owner.API.CancelBooking(ctx, k.GarageID, lateID, "Workshop closed")
	require.NoError(t, err)
	assert.Equal(t, "staff", staffCancelled.GetCancelledBy())

	mailWith(t, late.Email, visitorCancelled)

	// The cancelled booking is read-only on the page, and cannot be moved again.
	_, err = fixture.Anonymous(t).CancelPublicBooking(ctx, earlyToken, "")
	fixture.RequireAPIError(t, err, http.StatusConflict, "BOOKING_INVALID_TRANSITION")
}

// Scenario: E2E-BKG-033: a booking is marked a no-show only after its start; with
// manual confirmation after no-shows on, a contact with two no-shows in the
// garage gets requested instead of confirmed, whether the no-shows were of public
// bookings or of bookings staff made.
func TestTwoNoShowsMakeTheNextBookingWait(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg033")
	api := k.Owner.API

	settings := shopSettings(k.Slug)
	yes := true
	settings.AutoConfirm, settings.ManualAfterNoShows = &yes, &yes
	k.saveSettings(t, settings)

	v := newVisitor(t, "bkg033")

	first := k.mustSubmit(t, v, at(workingDay(1), 9, 0))

	verified, err := fixture.Anonymous(t).VerifyPublicBooking(ctx, first.GetId(), codeOf(t, v.Email, 1))
	require.NoError(t, err)
	assert.Equal(t, bookingv1.BookingStatus_BOOKING_STATUS_CONFIRMED, verified.GetStatus(), "no no-show yet")

	second := k.mustSubmit(t, v, at(workingDay(1), 10, 0))

	verified, err = fixture.Anonymous(t).VerifyPublicBooking(ctx, second.GetId(), codeOf(t, v.Email, 2))
	require.NoError(t, err)
	assert.Equal(t, bookingv1.BookingStatus_BOOKING_STATUS_CONFIRMED, verified.GetStatus())

	// Before the start: refused.
	_, err = api.MarkBookingNoShow(ctx, k.GarageID, first.GetId())
	fixture.RequireAPIError(t, err, http.StatusConflict, "BOOKING_INVALID_TRANSITION")

	for _, id := range []string{first.GetId(), second.GetId()} {
		timeshift.BookingStartedAgo(t, id)

		got, err := api.MarkBookingNoShow(ctx, k.GarageID, id)
		require.NoError(t, err)
		assert.Equal(t, bookingv1.BookingStatus_BOOKING_STATUS_NO_SHOW, got.GetStatus())
	}

	// The third booking of the contact waits for staff.
	third := k.mustSubmit(t, v, at(workingDay(2), 9, 0))

	verified, err = fixture.Anonymous(t).VerifyPublicBooking(ctx, third.GetId(), codeOf(t, v.Email, 3))
	require.NoError(t, err)
	assert.Equal(t, bookingv1.BookingStatus_BOOKING_STATUS_REQUESTED, verified.GetStatus(), "two no-shows: manual confirmation")
}

// Scenario: E2E-BKG-033 (partial): the no-shows of bookings that staff made count
// for the same e-mail address too, though they carry no hash of it until the
// no-show: the count is keyed by the contact, not by how the booking was made.
func TestTheNoShowsOfStaffBookingsCountToo(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg033-staff")
	api := k.Owner.API

	settings := shopSettings(k.Slug)
	yes := true
	settings.AutoConfirm, settings.ManualAfterNoShows = &yes, &yes
	k.saveSettings(t, settings)

	v := newVisitor(t, "bkg033-staff")

	// Staff book the contact: a walk-in customer with the address is made, and the
	// second booking is for that customer.
	var customerID, vehicleID string

	for _, hour := range []int{9, 10} {
		req := &bookingv1.CreateBookingRequest{JobIds: []string{k.JobID}, StartsAt: timestampOf(at(workingDay(1), hour, 0))}
		if customerID == "" {
			req.Contact = &bookingv1.BookingContact{Name: v.Name, Email: v.Email, Phone: v.Phone}
			req.VehiclePlate = v.Plate
		} else {
			req.CustomerId, req.VehicleId = customerID, vehicleID
		}

		booked, err := api.WithIdempotencyKey(uuidString()).CreateBooking(ctx, k.GarageID, req)
		require.NoError(t, err)

		customerID, vehicleID = booked.GetCustomerId(), booked.GetVehicleId()

		timeshift.BookingStartedAgo(t, booked.GetId())

		_, err = api.MarkBookingNoShow(ctx, k.GarageID, booked.GetId())
		require.NoError(t, err)
	}

	created := k.mustSubmit(t, v, at(workingDay(2), 9, 0))

	verified, err := fixture.Anonymous(t).VerifyPublicBooking(ctx, created.GetId(), codeOf(t, v.Email, 1))
	require.NoError(t, err)
	assert.Equal(t, bookingv1.BookingStatus_BOOKING_STATUS_REQUESTED, verified.GetStatus())
}

func timestampOf(t time.Time) *timestamppb.Timestamp { return timestamppb.New(t) }

func uuidString() string { return uuid.NewString() }

func garagePhone(phone string) *tenantv1.Garage { return &tenantv1.Garage{Phone: &phone} }
