package booking_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	bookingv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/booking/v1"
	licensev1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/license/v1"
	notificationv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/notification/v1"

	"github.com/viettechno/vietgara-backend/testing/blackbox/fixture"
	"github.com/viettechno/vietgara-backend/testing/blackbox/timeshift"
)

// reminded waits until the booking shows its reminder as sent.
func (k *kit) reminded(t *testing.T, id string) *bookingv1.Booking {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	for {
		got, err := k.Owner.API.GetBooking(ctx, k.GarageID, id)
		require.NoError(t, err)

		if got.GetReminderSentAt() != nil {
			return got
		}

		select {
		case <-ctx.Done():
			t.Fatalf("booking %s was not reminded in time", id)
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// Scenario: E2E-BKG-028: a confirmed booking is reminded once, 24 hours before its
// slot: no reminder while the start is further away, one e-mail in the customer's
// language with the time, the garage's phone and the manage link once it is within
// 24 hours, and no second one at the next runs of the job.
func TestAReminderGoesOnceBeforeTheSlot(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg028")
	phone := "0901234567"

	_, err := k.Owner.API.UpdateGarage(ctx, k.GarageID, garagePhone(phone), "phone")
	require.NoError(t, err)

	v := newVisitor(t, "bkg028")
	id, token := k.confirmed(t, v, at(workingDay(2), 10, 0))

	// BH2 and BH4: 30 hours ahead, confirmed long ago. The job runs, and finds nothing yet.
	timeshift.BookingStartsIn(t, id, 30*60)
	timeshift.BookingConfirmedAgo(t, id, 72)
	noMail(t, v.Email, visitorReminder)

	got, err := k.Owner.API.GetBooking(ctx, k.GarageID, id)
	require.NoError(t, err)
	assert.Nil(t, got.GetReminderSentAt(), "30 hours ahead is too early")

	// Within 24 hours: the reminder goes out.
	timeshift.BookingStartsIn(t, id, 20*60)

	msg := mailWith(t, v.Email, visitorReminder)
	assert.Contains(t, msg.Text, "Điện thoại: "+phone)
	assert.Contains(t, msg.Text, "/b/m#"+token, "the manage link")

	reminded := k.reminded(t, id)
	assert.NotNil(t, reminded.GetReminderSentAt())
	assert.Equal(t, "email", reminded.GetReminderChannel())

	// The job runs again and again: no second reminder.
	time.Sleep(7 * time.Second)

	n, err := fixture.Mailpit(t).Count(ctx, v.Email, visitorReminder)
	require.NoError(t, err)
	assert.Equal(t, 1, n)

	log, err := k.Owner.API.ListNotificationLog(ctx, k.GarageID, notificationv1.NotificationType_NOTIFICATION_TYPE_BOOKING_REMINDER,
		notificationv1.NotificationStatus_NOTIFICATION_STATUS_SENT)
	require.NoError(t, err)
	require.Len(t, log, 1, "one row of the log for it")
	assert.Equal(t, id, log[0].GetEntityId())
}

// Scenario: E2E-BKG-029: a booking confirmed less than 24 hours ahead gets only its
// confirmation, and one moved to less than 24 hours ahead only the e-mail of the
// move (D13, D27); one moved earlier than that is reminded for its new time.
func TestNoReminderForABookingConfirmedOrMovedWithinADay(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg029")

	settings := shopSettings(k.Slug)
	yes := true
	settings.AutoConfirm = &yes
	k.saveSettings(t, settings)

	late, moved, earlier := newVisitor(t, "bkg029.late"), newVisitor(t, "bkg029.moved"), newVisitor(t, "bkg029.earlier")

	// Confirmed by itself now; starts in 20 hours.
	lateID, _ := k.visit(t, late, at(workingDay(1), 10, 0))
	timeshift.BookingStartsIn(t, lateID, 20*60)

	// Confirmed long ago, then moved by the customer now; starts in 20 hours.
	movedID, movedVerified := k.visit(t, moved, at(workingDay(1), 11, 0))
	timeshift.BookingStartsIn(t, movedID, 50*60) // out of the 24 hours the job looks at, while it is moved
	timeshift.BookingConfirmedAgo(t, movedID, 72)

	_, err := fixture.Anonymous(t).ReschedulePublicBooking(ctx, movedVerified.GetManageToken(), at(workingDay(2), 9, 0))
	require.NoError(t, err)
	timeshift.BookingStartsIn(t, movedID, 20*60)

	// Confirmed long ago, moved long ago: reminded.
	earlierID, _ := k.visit(t, earlier, at(workingDay(1), 14, 30))
	timeshift.BookingConfirmedAgo(t, earlierID, 72)
	timeshift.BookingStartsIn(t, earlierID, 20*60)

	k.reminded(t, earlierID)
	mailWith(t, earlier.Email, visitorReminder)

	// The job has run since: the other two got no reminder.
	for _, v := range []*visitor{late, moved} {
		noMail(t, v.Email, visitorReminder)
	}

	for _, id := range []string{lateID, movedID} {
		got, err := k.Owner.API.GetBooking(ctx, k.GarageID, id)
		require.NoError(t, err)
		assert.Nil(t, got.GetReminderSentAt())
		assert.Equal(t, bookingv1.BookingStatus_BOOKING_STATUS_CONFIRMED, got.GetStatus())
	}

	mailWith(t, late.Email, "Lịch hẹn tại")
}

// Scenario: E2E-BKG-030: a garage whose plan excludes booking gets no reminder
// and no booking e-mail: the reminder is logged as skipped with reason disabled,
// the manage link answers 404 as an unknown page, a customer cannot cancel, and
// staff calls answer 402; the booking is kept.
func TestAPlanWithoutBookingGetsNoReminderAndNoManageLink(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg030")
	remA, canB := newVisitor(t, "bkg030.a"), newVisitor(t, "bkg030.b")

	remID, _ := k.confirmed(t, remA, at(workingDay(2), 10, 0))
	_, canToken := k.confirmed(t, canB, at(workingDay(2), 11, 0))

	// A staff move while the plan has booking: the customer is told.
	_, err := k.Owner.API.RescheduleBooking(ctx, k.GarageID, remID, &bookingv1.RescheduleBookingRequest{StartsAt: timestampOf(at(workingDay(3), 10, 0))})
	require.NoError(t, err)
	mailWith(t, remA.Email, visitorMoved)

	switchToPlan(t, k.Owner, "bkg030-no-booking", licensev1.Feature_FEATURE_BOOKING)

	// Due for a reminder: 20 hours ahead, confirmed two days ago and not moved since
	// (BH2, BH4). The plan changed first, so that the job meets it without booking.
	timeshift.BookingConfirmedAgo(t, remID, 48)
	timeshift.BookingStartsIn(t, remID, 20*60)

	// The reminder is skipped, with its reason, in the log.
	log := waitLog(t, k, notificationv1.NotificationType_NOTIFICATION_TYPE_BOOKING_REMINDER, notificationv1.NotificationStatus_NOTIFICATION_STATUS_SKIPPED)
	require.Len(t, log, 1)
	assert.Equal(t, notificationv1.NotificationSkipReason_NOTIFICATION_SKIP_REASON_DISABLED, log[0].GetReason())
	assert.Equal(t, remID, log[0].GetEntityId())

	noMail(t, remA.Email, visitorReminder)

	// The manage link answers as an unknown page: nothing is cancelled.
	_, err = fixture.Anonymous(t).CancelPublicBooking(ctx, canToken, "Change of plans")
	fixture.RequireAPIError(t, err, http.StatusNotFound, "BOOKING_PAGE_NOT_FOUND")

	noMail(t, canB.Email, visitorCancelled)

	// Staff calls are refused, and nothing is saved.
	_, err = k.Owner.API.ConfirmBooking(ctx, k.GarageID, remID)
	fixture.RequireAPIError(t, err, http.StatusPaymentRequired, "FEATURE_NOT_IN_PLAN")
}

// waitLog waits for the garage's log of the type and status to have an entry.
func waitLog(
	t *testing.T, k *kit, typ notificationv1.NotificationType, status notificationv1.NotificationStatus,
) []*notificationv1.NotificationLogEntry {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	for {
		entries, err := k.Owner.API.ListNotificationLog(ctx, k.GarageID, typ, status)
		require.NoError(t, err)

		if len(entries) > 0 {
			return entries
		}

		select {
		case <-ctx.Done():
			t.Fatalf("the log has no %s entry of %s", status, typ)
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// Scenario: E2E-BKG-038: the booking e-mail types are settings, the new ones of
// Release 14.2 among them: essential for the customer, switchable by the garage,
// and the marketing opt-out does not stop them.
func TestTheLifecycleEmailTypesAreEssentialSettings(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg038-lifecycle")

	settings, err := k.Owner.API.GetNotificationSettings(ctx, k.GarageID)
	require.NoError(t, err)

	types := map[notificationv1.NotificationType]*notificationv1.NotificationTypeSetting{}
	for _, s := range settings.GetTypes() {
		types[s.GetType()] = s
	}

	for _, typ := range []notificationv1.NotificationType{
		notificationv1.NotificationType_NOTIFICATION_TYPE_BOOKING_RESCHEDULED, notificationv1.NotificationType_NOTIFICATION_TYPE_BOOKING_CANCELLED,
		notificationv1.NotificationType_NOTIFICATION_TYPE_BOOKING_REMINDER,
	} {
		require.Contains(t, types, typ)
		assert.True(t, types[typ].GetEssential(), "%s is essential", typ)
		assert.Equal(t, notificationv1.NotificationAudience_NOTIFICATION_AUDIENCE_CUSTOMER, types[typ].GetAudience())
		assert.True(t, types[typ].GetEnabled())
	}

	require.Contains(t, types, notificationv1.NotificationType_NOTIFICATION_TYPE_BOOKING_CANCELLED_STAFF)
	assert.Equal(t, notificationv1.NotificationAudience_NOTIFICATION_AUDIENCE_STAFF, types[notificationv1.NotificationType_NOTIFICATION_TYPE_BOOKING_CANCELLED_STAFF].GetAudience())
	assert.False(t, types[notificationv1.NotificationType_NOTIFICATION_TYPE_BOOKING_CANCELLED_STAFF].GetEssential())

	// A type switched off is skipped and logged; the others still go.
	_, err = k.Owner.API.UpdateNotificationSettings(ctx, k.GarageID, "",
		&notificationv1.NotificationTypeSetting{Type: notificationv1.NotificationType_NOTIFICATION_TYPE_BOOKING_CANCELLED, Enabled: false})
	require.NoError(t, err)

	v := newVisitor(t, "bkg038-lifecycle")
	id, token := k.confirmed(t, v, at(workingDay(2), 10, 0))

	_, err = fixture.Anonymous(t).ReschedulePublicBooking(ctx, token, at(workingDay(3), 10, 0))
	require.NoError(t, err)
	mailWith(t, v.Email, visitorMoved)

	_, err = fixture.Anonymous(t).CancelPublicBooking(ctx, token, "")
	require.NoError(t, err)

	log := waitLog(t, k, notificationv1.NotificationType_NOTIFICATION_TYPE_BOOKING_CANCELLED, notificationv1.NotificationStatus_NOTIFICATION_STATUS_SKIPPED)
	assert.Equal(t, notificationv1.NotificationSkipReason_NOTIFICATION_SKIP_REASON_DISABLED, log[0].GetReason())
	assert.Equal(t, id, log[0].GetEntityId())

	mailWith(t, k.Owner.Email, ownerCancelled) // the staff notice is a type of its own
	noMail(t, v.Email, visitorCancelled)
}
