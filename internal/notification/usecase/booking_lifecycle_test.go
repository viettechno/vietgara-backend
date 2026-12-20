package usecase_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/notification/domain"
	"github.com/viettechno/vietgara-backend/internal/notification/usecase"
	"github.com/viettechno/vietgara-backend/internal/platform/feature"
)

func rescheduledPayload(status, changedBy string) string {
	return `{"booking_id":"` + bookingID + `","garage_id":"` + garageID + `","status":"` + status +
		`","previous_starts_at":"2026-12-02T03:00:00Z","starts_at":"2026-12-03T03:00:00Z","ends_at":"2026-12-03T04:00:00Z","changed_by":"` + changedBy + `"}`
}

func cancelledPayload(by string) string {
	return `{"booking_id":"` + bookingID + `","garage_id":"` + garageID + `","status":"cancelled","cancelled_by":"` + by + `"}`
}

type sentMail struct{ to, subject, text string }

// sendsAll captures every message the mailer gets.
func (d *garageDeps) sendsAll(n int) *[]sentMail {
	var sent []sentMail

	d.Mailer.EXPECT().Send(mock.Anything, mock.Anything).Run(func(_ mockContext, m mailMessage) {
		sent = append(sent, sentMail{m.ToEmail, m.Subject, m.Text})
	}).Return(nil).Times(n)

	return &sent
}

//nolint:funlen // one table of cases, read top to bottom
func TestHandleBookingRescheduled(t *testing.T) {
	t.Parallel()

	owner := usecase.UserInfo{ID: "owner", Email: "owner@example.com", FullName: "Minh", Locale: "vi"}

	t.Run("a customer's move tells the customer and the staff, who see what it needs of them", func(t *testing.T) {
		t.Parallel()

		uc, d := newGarageUseCase(t)
		d.garageReads(domain.Settings{})
		d.Bookings.EXPECT().Get(mock.Anything, garageID, bookingID).Return(visitorBooking(), nil).Once()
		d.Staff.EXPECT().Recipients(mock.Anything, garageID, []string(nil), "booking.write").Return([]usecase.UserInfo{owner, staffLan()}, nil).Once()
		d.notSuppressed("visitor@example.test")
		d.notSuppressed("owner@example.com")
		d.notSuppressed("lan@example.com")

		sent := d.sendsAll(3)
		rows := d.logged()

		require.NoError(t, uc.HandleBookingRescheduled(t.Context(), event(garageID, "booking.rescheduled", rescheduledPayload("requested", "customer"))))
		require.Len(t, *sent, 3)

		customer := (*sent)[0]
		assert.Equal(t, "visitor@example.test", customer.to)
		assert.Equal(t, "Your booking at Gara Anh Minh was moved", customer.subject)
		assert.Contains(t, customer.text, "from Wed 02/12/2026 10:00 (Vietnam time)", "the time it was moved from")
		assert.Contains(t, customer.text, "New time: Thu 03/12/2026 10:00 (Vietnam time)")
		assert.Contains(t, customer.text, "The garage will confirm the new time soon", "it went back to requested")
		assert.Contains(t, customer.text, "https://app.example.com/b/m#TOKEN", "the manage link")

		assert.Equal(t, "owner@example.com", (*sent)[1].to)
		assert.Equal(t, "Khách đã đổi giờ lịch hẹn: QA Visitor Hoa", (*sent)[1].subject)
		assert.Contains(t, (*sent)[1].text, "lịch hẹn đang chờ bạn xác nhận lại")
		assert.Equal(t, "Booking moved by the customer: QA Visitor Hoa", (*sent)[2].subject)
		assert.Contains(t, (*sent)[2].text, "it is waiting for your confirmation again")
		assert.Contains(t, (*sent)[2].text, "(was Wed 02/12/2026 10:00 (Vietnam time))")

		require.Len(t, *rows, 3)
		assert.Equal(t, domain.TypeBookingRescheduled, (*rows)[0].Type)
		assert.Equal(t, domain.TypeBookingNewStaff, (*rows)[1].Type, "booking_new_staff has one more trigger: a customer's move (D26)")
	})

	t.Run("a move that stays confirmed says so to the staff", func(t *testing.T) {
		t.Parallel()

		uc, d := newGarageUseCase(t)
		d.garageReads(domain.Settings{})
		d.Bookings.EXPECT().Get(mock.Anything, garageID, bookingID).Return(visitorBooking(), nil).Once()
		d.Staff.EXPECT().Recipients(mock.Anything, garageID, []string(nil), "booking.write").Return([]usecase.UserInfo{staffLan()}, nil).Once()
		d.notSuppressed("visitor@example.test")
		d.notSuppressed("lan@example.com")

		sent := d.sendsAll(2)
		d.logged()

		require.NoError(t, uc.HandleBookingRescheduled(t.Context(), event(garageID, "booking.rescheduled", rescheduledPayload("confirmed", "customer"))))
		assert.NotContains(t, (*sent)[0].text, "will confirm", "no confirmation is awaited")
		assert.Contains(t, (*sent)[1].text, "which stays confirmed")
	})

	t.Run("a move by staff tells the customer only, in the customer's language", func(t *testing.T) {
		t.Parallel()

		uc, d := newGarageUseCase(t)
		d.garageReads(domain.Settings{})

		b := visitorBooking()
		b.Locale = ""
		d.Bookings.EXPECT().Get(mock.Anything, garageID, bookingID).Return(b, nil).Once()
		d.notSuppressed("visitor@example.test")

		sent := d.sendsAll(1)
		d.logged()

		// No staff are read: the mock would fail the test.
		require.NoError(t, uc.HandleBookingRescheduled(t.Context(), event(garageID, "booking.rescheduled", rescheduledPayload("confirmed", "staff"))))
		assert.Equal(t, "Lịch hẹn tại Gara Anh Minh đã được đổi giờ", (*sent)[0].subject)
		assert.Contains(t, (*sent)[0].text, "từ 10:00 02/12/2026 (giờ Việt Nam)")
	})

	t.Run("a change of bay or technician at the same start tells nobody (Release 14.3)", func(t *testing.T) {
		t.Parallel()

		uc, _ := newGarageUseCase(t)
		payload := `{"booking_id":"` + bookingID + `","garage_id":"` + garageID + `","status":"confirmed",` +
			`"previous_starts_at":"2026-12-03T03:00:00Z","starts_at":"2026-12-03T03:00:00Z","bay_changed":true,"changed_by":"staff"}`

		// Nothing is read and nothing is sent: any call fails the test.
		require.NoError(t, uc.HandleBookingRescheduled(t.Context(), event(garageID, "booking.rescheduled", payload)))
	})

	t.Run("a switched-off type is skipped and logged, and the marketing opt-out does not stop it", func(t *testing.T) {
		t.Parallel()

		uc, d := newGarageUseCase(t)
		d.garageReads(domain.Settings{Off: map[domain.Type]bool{domain.TypeBookingRescheduled: true}})
		d.Bookings.EXPECT().Get(mock.Anything, garageID, bookingID).Return(visitorBooking(), nil).Once()
		rows := d.logged()

		require.NoError(t, uc.HandleBookingRescheduled(t.Context(), event(garageID, "booking.rescheduled", rescheduledPayload("confirmed", "staff"))))
		require.Len(t, *rows, 1)
		assert.Equal(t, domain.SkipDisabled, (*rows)[0].SkipReason)
		assert.Equal(t, domain.TypeBookingRescheduled, (*rows)[0].Type)

		assert.True(t, domain.TypeBookingRescheduled.Essential())
	})

	t.Run("a garage whose plan excludes booking gets its e-mails skipped", func(t *testing.T) {
		t.Parallel()

		_, d := newGarageUseCase(t)
		uc := onPlan(d, &planChecker{excluded: []feature.Feature{feature.Booking}})
		d.garageReads(domain.Settings{})
		d.Bookings.EXPECT().Get(mock.Anything, garageID, bookingID).Return(visitorBooking(), nil).Once()
		d.Staff.EXPECT().Recipients(mock.Anything, garageID, []string(nil), "booking.write").Return([]usecase.UserInfo{staffLan()}, nil).Once()
		rows := d.logged()

		require.NoError(t, uc.HandleBookingRescheduled(t.Context(), event(garageID, "booking.rescheduled", rescheduledPayload("requested", "customer"))))
		require.Len(t, *rows, 2)

		for _, r := range *rows {
			assert.Equal(t, domain.StatusSkipped, r.Status)
			assert.Equal(t, domain.SkipDisabled, r.SkipReason)
		}
	})

	t.Run("a malformed event is dropped, a failure is returned", func(t *testing.T) {
		t.Parallel()

		uc, d := newGarageUseCase(t)
		require.NoError(t, uc.HandleBookingRescheduled(t.Context(), event(garageID, "booking.rescheduled", `{`)))
		require.NoError(t, uc.HandleBookingRescheduled(t.Context(), event(garageID, "booking.rescheduled", `{}`)))
		require.NoError(t, uc.HandleBookingRescheduled(t.Context(), event("", "booking.rescheduled", rescheduledPayload("requested", "staff"))))

		d.Settings.EXPECT().Get(mock.Anything, garageID).Return(domain.Settings{}, errBoom).Once()
		require.ErrorIs(t, uc.HandleBookingRescheduled(t.Context(), event(garageID, "booking.rescheduled", rescheduledPayload("requested", "staff"))), errBoom)

		// A booking that is gone is dropped.
		uc, d = newGarageUseCase(t)
		d.garageReads(domain.Settings{})
		d.Bookings.EXPECT().Get(mock.Anything, garageID, bookingID).Return(usecase.BookingInfo{}, usecase.ErrBookingNotFound).Once()
		require.NoError(t, uc.HandleBookingRescheduled(t.Context(), event(garageID, "booking.rescheduled", rescheduledPayload("requested", "staff"))))
	})
}

func TestHandleBookingCancelled(t *testing.T) {
	t.Parallel()

	t.Run("a customer's cancel tells the customer and the staff", func(t *testing.T) {
		t.Parallel()

		uc, d := newGarageUseCase(t)
		d.garageReads(domain.Settings{})
		d.Bookings.EXPECT().Get(mock.Anything, garageID, bookingID).Return(visitorBooking(), nil).Once()
		d.Staff.EXPECT().Recipients(mock.Anything, garageID, []string(nil), "booking.write").Return([]usecase.UserInfo{staffLan()}, nil).Once()
		d.notSuppressed("visitor@example.test")
		d.notSuppressed("lan@example.com")

		sent := d.sendsAll(2)
		rows := d.logged()

		require.NoError(t, uc.HandleBookingCancelled(t.Context(), event(garageID, "booking.cancelled", cancelledPayload("customer"))))

		assert.Equal(t, "Your booking at Gara Anh Minh was cancelled", (*sent)[0].subject)
		assert.Contains(t, (*sent)[0].text, "cancelled at your request")
		assert.Contains(t, (*sent)[0].text, "https://app.example.com/b/m#TOKEN", "the e-mails keep the link")
		assert.Equal(t, "A customer cancelled a booking: QA Visitor Hoa", (*sent)[1].subject)
		assert.Contains(t, (*sent)[1].text, "https://app.example.com/garages/"+garageID+"/bookings")

		require.Len(t, *rows, 2)
		assert.Equal(t, domain.TypeBookingCancelled, (*rows)[0].Type)
		assert.Equal(t, domain.TypeBookingCancelledStaff, (*rows)[1].Type)
	})

	t.Run("a cancel by staff tells the customer only", func(t *testing.T) {
		t.Parallel()

		uc, d := newGarageUseCase(t)
		d.garageReads(domain.Settings{})
		d.Bookings.EXPECT().Get(mock.Anything, garageID, bookingID).Return(visitorBooking(), nil).Once()
		d.notSuppressed("visitor@example.test")

		sent := d.sendsAll(1)
		d.logged()

		require.NoError(t, uc.HandleBookingCancelled(t.Context(), event(garageID, "booking.cancelled", cancelledPayload("staff"))))
		assert.Contains(t, (*sent)[0].text, "Gara Anh Minh cancelled your booking")
		assert.Contains(t, (*sent)[0].text, "To book again, call the garage: 0901234567")
	})

	t.Run("the staff notice can be switched off by itself", func(t *testing.T) {
		t.Parallel()

		uc, d := newGarageUseCase(t)
		d.garageReads(domain.Settings{Off: map[domain.Type]bool{domain.TypeBookingCancelledStaff: true}})
		d.Bookings.EXPECT().Get(mock.Anything, garageID, bookingID).Return(visitorBooking(), nil).Once()
		d.Staff.EXPECT().Recipients(mock.Anything, garageID, []string(nil), "booking.write").Return([]usecase.UserInfo{staffLan()}, nil).Once()
		d.notSuppressed("visitor@example.test")

		d.sendsAll(1)
		rows := d.logged()

		require.NoError(t, uc.HandleBookingCancelled(t.Context(), event(garageID, "booking.cancelled", cancelledPayload("customer"))))
		require.Len(t, *rows, 2)
		assert.Equal(t, domain.StatusSent, (*rows)[0].Status)
		assert.Equal(t, domain.SkipDisabled, (*rows)[1].SkipReason)
	})

	t.Run("the staff who handle bookings cannot be read", func(t *testing.T) {
		t.Parallel()

		uc, d := newGarageUseCase(t)
		d.garageReads(domain.Settings{})
		d.Bookings.EXPECT().Get(mock.Anything, garageID, bookingID).Return(visitorBooking(), nil).Once()
		d.Staff.EXPECT().Recipients(mock.Anything, garageID, []string(nil), "booking.write").Return(nil, errBoom).Once()
		d.notSuppressed("visitor@example.test")
		d.sendsAll(1)
		d.logged()

		require.ErrorIs(t, uc.HandleBookingCancelled(t.Context(), event(garageID, "booking.cancelled", cancelledPayload("customer"))), errBoom)
	})
}

func TestBookingReminder(t *testing.T) {
	t.Parallel()

	t.Run("sends the reminder with the time, the phone and the manage link", func(t *testing.T) {
		t.Parallel()

		uc, d := newGarageUseCase(t)
		d.garageReads(domain.Settings{})
		d.Bookings.EXPECT().Get(mock.Anything, garageID, bookingID).Return(visitorBooking(), nil).Once()
		d.notSuppressed("visitor@example.test")

		sent := d.sendsAll(1)
		rows := d.logged()

		ok, err := uc.BookingReminder(t.Context(), garageID, bookingID)
		require.NoError(t, err)
		assert.True(t, ok)
		assert.Equal(t, "Booking reminder at Gara Anh Minh: Thu 03/12/2026 10:00 (Vietnam time)", (*sent)[0].subject)
		assert.Contains(t, (*sent)[0].text, "within the next 24 hours")
		assert.Contains(t, (*sent)[0].text, "Phone: 0901234567")
		assert.Contains(t, (*sent)[0].text, "https://app.example.com/b/m#TOKEN")

		require.Len(t, *rows, 1)
		assert.Equal(t, domain.TypeBookingReminder, (*rows)[0].Type)
		assert.Equal(t, domain.StatusSent, (*rows)[0].Status)
		assert.Empty(t, (*rows)[0].EventID, "the job owns the schedule, not an event")
	})

	t.Run("a switched-off type, a plan without booking and a contact with no address are logged as skipped", func(t *testing.T) {
		t.Parallel()

		for name, tc := range map[string]struct {
			settings domain.Settings
			plan     *planChecker
			email    string
			reason   domain.SkipReason
		}{
			"the garage switched it off": {domain.Settings{Off: map[domain.Type]bool{domain.TypeBookingReminder: true}}, nil, "visitor@example.test", domain.SkipDisabled},
			"the plan has no booking":    {domain.Settings{}, &planChecker{excluded: []feature.Feature{feature.Booking}}, "visitor@example.test", domain.SkipDisabled},
			"no address":                 {domain.Settings{}, nil, "", domain.SkipNoEmail},
		} {
			uc, d := newGarageUseCase(t)
			if tc.plan != nil {
				uc = onPlan(d, tc.plan)
			}

			d.garageReads(tc.settings)

			b := visitorBooking()
			b.ContactEmail = tc.email
			d.Bookings.EXPECT().Get(mock.Anything, garageID, bookingID).Return(b, nil).Once()

			rows := d.logged()

			ok, err := uc.BookingReminder(t.Context(), garageID, bookingID)
			require.NoError(t, err, name)
			assert.False(t, ok, name)
			require.Len(t, *rows, 1, name)
			assert.Equal(t, domain.StatusSkipped, (*rows)[0].Status, name)
			assert.Equal(t, tc.reason, (*rows)[0].SkipReason, name)
		}
	})

	t.Run("failures are returned", func(t *testing.T) {
		t.Parallel()

		uc, d := newGarageUseCase(t)
		d.Settings.EXPECT().Get(mock.Anything, garageID).Return(domain.Settings{}, errBoom).Once()

		_, err := uc.BookingReminder(t.Context(), garageID, bookingID)
		require.ErrorIs(t, err, errBoom)

		uc, d = newGarageUseCase(t)
		d.garageReads(domain.Settings{})
		d.Bookings.EXPECT().Get(mock.Anything, garageID, bookingID).Return(usecase.BookingInfo{}, errBoom).Once()

		_, err = uc.BookingReminder(t.Context(), garageID, bookingID)
		require.ErrorIs(t, err, errBoom)

		uc, d = newGarageUseCase(t)
		d.garageReads(domain.Settings{})
		d.Bookings.EXPECT().Get(mock.Anything, garageID, bookingID).Return(visitorBooking(), nil).Once()
		d.notSuppressed("visitor@example.test")
		d.Mailer.EXPECT().Send(mock.Anything, mock.Anything).Return(errBoom).Once()
		d.Log.EXPECT().Failed(mock.Anything, mock.Anything).Return(nil).Once()

		ok, err := uc.BookingReminder(t.Context(), garageID, bookingID)
		require.ErrorIs(t, err, errBoom, "the reminder is tried again at the next run")
		assert.False(t, ok)
	})
}
