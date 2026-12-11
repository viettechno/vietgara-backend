package usecase_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/notification/domain"
	"github.com/viettechno/vietgara-backend/internal/notification/usecase"
	"github.com/viettechno/vietgara-backend/internal/platform/feature"
	"github.com/viettechno/vietgara-backend/internal/platform/mail"
)

type mailMessage = mail.Message

const bookingID = "88888888-8888-8888-8888-888888888888"

func bookingPayload(origin string) string {
	return `{"booking_id":"` + bookingID + `","garage_id":"` + garageID + `","status":"requested","origin":"` + origin + `"}`
}

func visitorBooking() usecase.BookingInfo {
	return usecase.BookingInfo{
		ID: bookingID, CustomerID: customerID, ContactName: "QA Visitor Hoa", ContactEmail: "visitor@example.test", Locale: "en",
		VehiclePlate: "29B-130.13", StartsAt: time.Date(2026, 12, 3, 3, 0, 0, 0, time.UTC), Timezone: "Asia/Ho_Chi_Minh",
		JobNames: []string{"Wheel alignment", "Oil change"}, ManageToken: "TOKEN",
	}
}

func TestSendBookingCode(t *testing.T) {
	t.Parallel()

	req := usecase.BookingCodeRequest{
		GarageID: garageID, BookingID: bookingID, Name: "Hoa", Email: "visitor@example.test", Locale: "en", Code: "123456", Minutes: 10,
	}

	t.Run("sends the code as the platform with the garage's name and reply-to", func(t *testing.T) {
		t.Parallel()

		uc, d := newGarageUseCase(t)
		d.garageReads(domain.Settings{})
		d.notSuppressed("visitor@example.test")

		msg := d.sentMessage()
		rows := d.logged()

		require.NoError(t, uc.SendBookingCode(t.Context(), req))
		assert.Equal(t, "Your booking code: 123456", msg.Subject)
		assert.Contains(t, msg.Text, "123456")
		assert.Contains(t, msg.Text, "10 minutes")
		assert.Equal(t, "Gara Anh Minh", msg.FromName)
		assert.Equal(t, "gara@example.com", msg.ReplyTo)
		assert.Empty(t, msg.Headers, "an essential e-mail has no unsubscribe")

		require.Len(t, *rows, 1)
		assert.Equal(t, domain.TypeBookingCode, (*rows)[0].Type)
		assert.Equal(t, "booking", (*rows)[0].EntityType)
		assert.Equal(t, bookingID, (*rows)[0].EntityID)
		assert.Equal(t, domain.StatusSent, (*rows)[0].Status)
	})

	t.Run("a switch-off cannot stop it, the vietnamese is the default", func(t *testing.T) {
		t.Parallel()

		uc, d := newGarageUseCase(t)
		d.garageReads(domain.Settings{Off: map[domain.Type]bool{domain.TypeBookingCode: true}})
		d.notSuppressed("visitor@example.test")

		msg := d.sentMessage()
		d.logged()

		req := req
		req.Locale = ""

		require.NoError(t, uc.SendBookingCode(t.Context(), req))
		assert.Equal(t, "Mã xác nhận lịch hẹn: 123456", msg.Subject)
	})

	t.Run("an address that cannot receive e-mail is an error, not a silent success", func(t *testing.T) {
		t.Parallel()

		uc, d := newGarageUseCase(t)
		d.garageReads(domain.Settings{})
		d.Suppressions.EXPECT().Suppressed(mock.Anything, "visitor@example.test").Return(true, nil).Once()
		d.logged()

		require.ErrorIs(t, uc.SendBookingCode(t.Context(), req), usecase.ErrNotDelivered)
	})

	t.Run("failures are returned", func(t *testing.T) {
		t.Parallel()

		uc, d := newGarageUseCase(t)
		d.Settings.EXPECT().Get(mock.Anything, garageID).Return(domain.Settings{}, errBoom).Once()
		require.ErrorIs(t, uc.SendBookingCode(t.Context(), req), errBoom)

		uc, d = newGarageUseCase(t)
		d.garageReads(domain.Settings{})
		d.notSuppressed("visitor@example.test")
		d.Mailer.EXPECT().Send(mock.Anything, mock.Anything).Return(errBoom).Once()
		d.Log.EXPECT().Failed(mock.Anything, mock.Anything).Return(nil).Once()
		require.ErrorIs(t, uc.SendBookingCode(t.Context(), req), errBoom)
	})
}

func TestBookingCodeDeliverable(t *testing.T) {
	t.Parallel()

	uc, d := newGarageUseCase(t)
	d.notSuppressed("visitor@example.test")

	ok, err := uc.BookingCodeDeliverable(t.Context(), "visitor@example.test")
	require.NoError(t, err)
	assert.True(t, ok)

	d.Suppressions.EXPECT().Suppressed(mock.Anything, "bounced@example.test").Return(true, nil).Once()

	ok, err = uc.BookingCodeDeliverable(t.Context(), "bounced@example.test")
	require.NoError(t, err)
	assert.False(t, ok, "a bounce or a complaint cannot receive the code, and nothing is sent to find out")

	d.Suppressions.EXPECT().Suppressed(mock.Anything, "x@example.test").Return(false, errBoom).Once()

	_, err = uc.BookingCodeDeliverable(t.Context(), "x@example.test")
	require.ErrorIs(t, err, errBoom)
}

//nolint:funlen // one table of cases, read top to bottom
func TestHandleBookingRequested(t *testing.T) {
	t.Parallel()

	owner := usecase.UserInfo{ID: "owner", Email: "owner@example.com", FullName: "Minh", Locale: "vi"}

	t.Run("tells the customer and the staff who handle bookings", func(t *testing.T) {
		t.Parallel()

		uc, d := newGarageUseCase(t)
		d.garageReads(domain.Settings{})
		d.Bookings.EXPECT().Get(mock.Anything, garageID, bookingID).Return(visitorBooking(), nil).Once()
		d.Staff.EXPECT().Recipients(mock.Anything, garageID, []string(nil), "booking.write").Return([]usecase.UserInfo{owner, staffLan()}, nil).Once()
		d.notSuppressed("visitor@example.test")
		d.notSuppressed("owner@example.com")
		d.notSuppressed("lan@example.com")

		var sent []struct{ to, subject, text string }

		d.Mailer.EXPECT().Send(mock.Anything, mock.Anything).Run(func(_ mockContext, m mailMessage) {
			sent = append(sent, struct{ to, subject, text string }{m.ToEmail, m.Subject, m.Text})
		}).Return(nil).Times(3)
		rows := d.logged()

		require.NoError(t, uc.HandleBookingRequested(t.Context(), event(garageID, "booking.requested", bookingPayload(""))))
		require.Len(t, sent, 3)

		customer := sent[0]
		assert.Equal(t, "visitor@example.test", customer.to)
		assert.Equal(t, "Booking request received by Gara Anh Minh", customer.subject)
		assert.Contains(t, customer.text, "https://app.example.com/b/m#TOKEN", "the manage link, built from the token the port gave")
		assert.Contains(t, customer.text, "03/12/2026 10:00", "the clock of the garage")
		assert.Contains(t, customer.text, "Vietnam time")
		assert.Contains(t, customer.text, "Wheel alignment, Oil change")
		assert.Contains(t, customer.text, "final price comes from the quote", "the quote sentence of D12")
		assert.Contains(t, customer.text, "Hello QA Visitor Hoa")

		assert.Equal(t, "owner@example.com", sent[1].to)
		assert.Equal(t, "Yêu cầu đặt lịch mới: QA Visitor Hoa", sent[1].subject, "the owner reads it in Vietnamese")
		assert.Contains(t, sent[1].text, "Xin chào Minh", "the staff member is greeted by their own name")
		assert.Contains(t, sent[1].text, "https://app.example.com/garages/"+garageID+"/bookings")
		assert.Equal(t, "New booking request: QA Visitor Hoa", sent[2].subject)

		require.Len(t, *rows, 3)
		assert.Equal(t, domain.TypeBookingReceived, (*rows)[0].Type)
		assert.Equal(t, domain.TypeBookingNewStaff, (*rows)[1].Type)
		assert.Equal(t, "event-1", (*rows)[0].EventID)
	})

	t.Run("the marketing opt-out does not stop the customer's e-mail", func(t *testing.T) {
		t.Parallel()

		uc, d := newGarageUseCase(t)
		d.garageReads(domain.Settings{})

		b := visitorBooking()
		d.Bookings.EXPECT().Get(mock.Anything, garageID, bookingID).Return(b, nil).Once()
		d.Staff.EXPECT().Recipients(mock.Anything, garageID, []string(nil), "booking.write").Return(nil, nil).Once()
		d.notSuppressed("visitor@example.test")

		msg := d.sentMessage()
		d.logged()

		require.NoError(t, uc.HandleBookingRequested(t.Context(), event(garageID, "booking.requested", bookingPayload(""))))
		assert.NotEmpty(t, msg.Subject)
		assert.Empty(t, msg.Headers["List-Unsubscribe"])
	})

	t.Run("a switched-off type is skipped and logged", func(t *testing.T) {
		t.Parallel()

		uc, d := newGarageUseCase(t)
		d.garageReads(domain.Settings{Off: map[domain.Type]bool{domain.TypeBookingReceived: true, domain.TypeBookingNewStaff: true}})
		d.Bookings.EXPECT().Get(mock.Anything, garageID, bookingID).Return(visitorBooking(), nil).Once()
		d.Staff.EXPECT().Recipients(mock.Anything, garageID, []string(nil), "booking.write").Return([]usecase.UserInfo{owner}, nil).Once()
		rows := d.logged()

		require.NoError(t, uc.HandleBookingRequested(t.Context(), event(garageID, "booking.requested", bookingPayload(""))))
		require.Len(t, *rows, 2)

		for _, r := range *rows {
			assert.Equal(t, domain.StatusSkipped, r.Status)
			assert.Equal(t, domain.SkipDisabled, r.SkipReason)
		}
	})

	t.Run("a contact with no address is logged as skipped", func(t *testing.T) {
		t.Parallel()

		uc, d := newGarageUseCase(t)
		d.garageReads(domain.Settings{})

		b := visitorBooking()
		b.ContactEmail = ""
		d.Bookings.EXPECT().Get(mock.Anything, garageID, bookingID).Return(b, nil).Once()
		d.Staff.EXPECT().Recipients(mock.Anything, garageID, []string(nil), "booking.write").Return(nil, nil).Once()
		rows := d.logged()

		require.NoError(t, uc.HandleBookingRequested(t.Context(), event(garageID, "booking.requested", bookingPayload(""))))
		require.Len(t, *rows, 1)
		assert.Equal(t, domain.SkipNoEmail, (*rows)[0].SkipReason)
	})

	t.Run("a plan without booking skips every booking e-mail, reason disabled", func(t *testing.T) {
		t.Parallel()

		_, d := newGarageUseCase(t)
		uc := onPlan(d, &planChecker{excluded: []feature.Feature{feature.Booking}})
		d.garageReads(domain.Settings{})
		d.Bookings.EXPECT().Get(mock.Anything, garageID, bookingID).Return(visitorBooking(), nil).Once()
		d.Staff.EXPECT().Recipients(mock.Anything, garageID, []string(nil), "booking.write").Return([]usecase.UserInfo{owner}, nil).Once()
		rows := d.logged()

		require.NoError(t, uc.HandleBookingRequested(t.Context(), event(garageID, "booking.requested", bookingPayload(""))))
		require.Len(t, *rows, 2)

		for _, r := range *rows {
			assert.Equal(t, domain.SkipDisabled, r.SkipReason)
		}
	})

	t.Run("a failure is returned so the event comes again, a booking that is gone drops it", func(t *testing.T) {
		t.Parallel()

		uc, d := newGarageUseCase(t)
		d.garageReads(domain.Settings{})
		d.Bookings.EXPECT().Get(mock.Anything, garageID, bookingID).Return(usecase.BookingInfo{}, errBoom).Once()
		require.ErrorIs(t, uc.HandleBookingRequested(t.Context(), event(garageID, "booking.requested", bookingPayload(""))), errBoom)

		uc, d = newGarageUseCase(t)
		d.garageReads(domain.Settings{})
		d.Bookings.EXPECT().Get(mock.Anything, garageID, bookingID).Return(usecase.BookingInfo{}, usecase.ErrBookingNotFound).Once()
		require.NoError(t, uc.HandleBookingRequested(t.Context(), event(garageID, "booking.requested", bookingPayload(""))))

		uc, _ = newGarageUseCase(t)
		require.NoError(t, uc.HandleBookingRequested(t.Context(), event(garageID, "booking.requested", `nope`)))
		require.NoError(t, uc.HandleBookingRequested(t.Context(), event("", "booking.requested", bookingPayload(""))))
		require.NoError(t, uc.HandleBookingRequested(t.Context(), event(garageID, "booking.requested", `{}`)))

		uc, d = newGarageUseCase(t)
		d.garageReads(domain.Settings{})
		d.Bookings.EXPECT().Get(mock.Anything, garageID, bookingID).Return(visitorBooking(), nil).Once()
		d.Staff.EXPECT().Recipients(mock.Anything, garageID, []string(nil), "booking.write").Return(nil, errBoom).Once()
		d.notSuppressed("visitor@example.test")
		d.sentMessage()
		d.logged()
		require.ErrorIs(t, uc.HandleBookingRequested(t.Context(), event(garageID, "booking.requested", bookingPayload(""))), errBoom)
	})
}

func TestHandleBookingConfirmed(t *testing.T) {
	t.Parallel()

	owner := usecase.UserInfo{ID: "owner", Email: "owner@example.com", FullName: "Minh", Locale: "en"}

	t.Run("staff confirmation tells the customer only", func(t *testing.T) {
		t.Parallel()

		uc, d := newGarageUseCase(t)
		d.garageReads(domain.Settings{})
		d.Bookings.EXPECT().Get(mock.Anything, garageID, bookingID).Return(visitorBooking(), nil).Once()
		d.notSuppressed("visitor@example.test")

		msg := d.sentMessage()
		rows := d.logged()

		require.NoError(t, uc.HandleBookingConfirmed(t.Context(), event(garageID, "booking.confirmed", bookingPayload("staff"))))
		assert.Equal(t, "Your booking at Gara Anh Minh is confirmed", msg.Subject)
		assert.Contains(t, msg.Text, "final price comes from the quote")
		require.Len(t, *rows, 1)
		assert.Equal(t, domain.TypeBookingConfirmed, (*rows)[0].Type)
	})

	t.Run("an auto-confirmed public booking also tells the staff", func(t *testing.T) {
		t.Parallel()

		uc, d := newGarageUseCase(t)
		d.garageReads(domain.Settings{})
		d.Bookings.EXPECT().Get(mock.Anything, garageID, bookingID).Return(visitorBooking(), nil).Once()
		d.Staff.EXPECT().Recipients(mock.Anything, garageID, []string(nil), "booking.write").Return([]usecase.UserInfo{owner}, nil).Once()
		d.notSuppressed("visitor@example.test")
		d.notSuppressed("owner@example.com")

		var subjects []string

		d.Mailer.EXPECT().Send(mock.Anything, mock.Anything).Run(func(_ mockContext, m mailMessage) { subjects = append(subjects, m.Subject) }).Return(nil).Twice()
		d.logged()

		require.NoError(t, uc.HandleBookingConfirmed(t.Context(), event(garageID, "booking.confirmed", bookingPayload("public_verify"))))
		assert.Equal(t, []string{"Your booking at Gara Anh Minh is confirmed", "New booking confirmed: QA Visitor Hoa"}, subjects)
	})
}

func TestHandleBookingRejected(t *testing.T) {
	t.Parallel()

	uc, d := newGarageUseCase(t)
	d.garageReads(domain.Settings{})
	d.Bookings.EXPECT().Get(mock.Anything, garageID, bookingID).Return(visitorBooking(), nil).Once()
	d.notSuppressed("visitor@example.test")

	msg := d.sentMessage()
	rows := d.logged()

	require.NoError(t, uc.HandleBookingRejected(t.Context(), event(garageID, "booking.rejected", bookingPayload(""))))
	assert.Equal(t, "Your booking at Gara Anh Minh could not be taken", msg.Subject)
	assert.NotContains(t, msg.Text, "reason", "the reason is free text and stays out (D30)")
	require.Len(t, *rows, 1)
	assert.Equal(t, domain.TypeBookingRejected, (*rows)[0].Type)
}

func TestTheTimeIsWrittenInTheGaragesZoneWithItsLabel(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		locale, zone, want string
	}{
		"vietnamese": {locale: "vi", zone: "Asia/Ho_Chi_Minh", want: "10:00 03/12/2026 (giờ Việt Nam)"},
		"english":    {locale: "en", zone: "Asia/Ho_Chi_Minh", want: "Thu 03/12/2026 10:00 (Vietnam time)"},
		"other zone": {locale: "vi", zone: "Asia/Tokyo", want: "12:00 03/12/2026 (Asia/Tokyo)"},
		"bad zone":   {locale: "vi", zone: "nowhere", want: "03:00 03/12/2026 (UTC)"},
	} {
		uc, d := newGarageUseCase(t)
		d.garageReads(domain.Settings{})

		b := visitorBooking()
		b.Locale, b.Timezone = tc.locale, tc.zone
		d.Bookings.EXPECT().Get(mock.Anything, garageID, bookingID).Return(b, nil).Once()
		d.notSuppressed("visitor@example.test")

		msg := d.sentMessage()
		d.logged()

		require.NoError(t, uc.HandleBookingRejected(t.Context(), event(garageID, "booking.rejected", bookingPayload(""))), name)
		assert.Contains(t, msg.Text, tc.want, name)
	}
}
