package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"time"

	"github.com/viettechno/vietgara-backend/internal/notification/domain"
	"github.com/viettechno/vietgara-backend/internal/platform/mail"
	"github.com/viettechno/vietgara-backend/internal/platform/outbox"
)

// bySideCustomer is the actor of a booking.rescheduled or booking.cancelled event
// when the customer moved or cancelled the booking themselves.
const bySideCustomer = "customer"

// lifecyclePayload is what the booking.rescheduled and booking.cancelled events
// carry: identifiers, the status, the earlier start and the actor, never contact
// data or free text (D30).
type lifecyclePayload struct {
	BookingID        string    `json:"booking_id"`
	Status           string    `json:"status"`
	PreviousStartsAt time.Time `json:"previous_starts_at"`
	StartsAt         time.Time `json:"starts_at"`
	ChangedBy        string    `json:"changed_by"`
	CancelledBy      string    `json:"cancelled_by"`
}

// HandleBookingRescheduled tells the customer that their booking was moved,
// whoever moved it (the customer gets the confirmation of their own change too),
// and, when the customer moved it, the staff who handle bookings and the owner
// (booking_new_staff, LLD 12.8, D26, D32).
func (uc *NotificationUseCase) HandleBookingRescheduled(ctx context.Context, event outbox.Event) error {
	// Staff can change a booking's bay or technician without moving it in time
	// (Release 14.3): the event is published, but nobody is told of a move.
	var moved lifecyclePayload
	if err := json.Unmarshal(event.Data, &moved); err == nil && !moved.StartsAt.IsZero() && moved.StartsAt.Equal(moved.PreviousStartsAt) {
		return nil
	}

	return uc.handleLifecycle(ctx, event, func(p lifecyclePayload, b BookingInfo) lifecycleMails {
		data := map[string]any{
			"PreviousWhen": formatWhen(p.PreviousStartsAt, b.Timezone, b.Locale),
			"Requested":    p.Status == "requested",
		}

		return lifecycleMails{
			customer:    lifecycleMail{typ: domain.TypeBookingRescheduled, template: mail.TemplateBookingRescheduled, data: data},
			staff:       lifecycleMail{typ: domain.TypeBookingNewStaff, template: mail.TemplateBookingNewStaff, data: withMoved(data, p)},
			notifyStaff: p.ChangedBy == bySideCustomer,
		}
	})
}

// withMoved marks the staff notice as the notice of a customer's move: a booking
// that was moved, and still waits for confirmation when it is requested.
func withMoved(data map[string]any, p lifecyclePayload) map[string]any {
	out := cloneData(data)
	out["Moved"] = true
	out["Confirmed"] = p.Status == "confirmed"

	return out
}

// HandleBookingCancelled tells the customer that their booking was cancelled,
// whoever cancelled it, and, when the customer did, the staff who handle bookings
// and the owner (booking_cancelled_staff, LLD 12.8, D32). The reason is free text
// and stays out of the event and the e-mails (D30).
func (uc *NotificationUseCase) HandleBookingCancelled(ctx context.Context, event outbox.Event) error {
	return uc.handleLifecycle(ctx, event, func(p lifecyclePayload, _ BookingInfo) lifecycleMails {
		byCustomer := p.CancelledBy == bySideCustomer
		data := map[string]any{"ByCustomer": byCustomer}

		return lifecycleMails{
			customer:    lifecycleMail{typ: domain.TypeBookingCancelled, template: mail.TemplateBookingCancelled, data: data},
			staff:       lifecycleMail{typ: domain.TypeBookingCancelledStaff, template: mail.TemplateBookingCancelledStaff, data: data},
			notifyStaff: byCustomer,
		}
	})
}

type lifecycleMail struct {
	typ      domain.Type
	template string
	data     map[string]any
}

type lifecycleMails struct {
	customer, staff lifecycleMail
	notifyStaff     bool
}

// handleLifecycle reads the booking an event of Release 14.2 is about and sends
// the customer's e-mail and, when mails say so, the staff's.
func (uc *NotificationUseCase) handleLifecycle(
	ctx context.Context, event outbox.Event, mailsOf func(lifecyclePayload, BookingInfo) lifecycleMails,
) error {
	var p lifecyclePayload
	if err := json.Unmarshal(event.Data, &p); err != nil || p.BookingID == "" || event.GarageID == "" {
		return nil //nolint:nilerr // a malformed event cannot succeed on retry: drop it
	}

	return uc.guard(event, func() error {
		settings, garage, err := uc.settingsOf(ctx, event.GarageID)
		if err != nil {
			return err
		}

		b, err := uc.Bookings.Get(ctx, event.GarageID, p.BookingID)
		if err != nil {
			return err
		}

		mails := mailsOf(p, b)
		base := bookingData(b, uc.BaseURL, event.GarageID)
		customer := CustomerInfo{ID: b.CustomerID, Name: b.ContactName, Email: b.ContactEmail, Locale: b.Locale}

		_, customerErr := uc.toCustomer(ctx, settings, garage, customer, note{
			typ: mails.customer.typ, garageID: event.GarageID, entityType: entityBooking, entityID: p.BookingID, eventID: event.ID,
			template: mails.customer.template, data: merge(base, mails.customer.data),
		})

		var staffErr error

		if mails.notifyStaff {
			staffErr = uc.bookingStaffMail(ctx, settings, garage, event, b, mails.staff, merge(base, mails.staff.data))
		}

		return errors.Join(customerErr, staffErr)
	})
}

// bookingStaffMail sends one staff notice of a booking to the owner and the staff
// who handle bookings.
func (uc *NotificationUseCase) bookingStaffMail(
	ctx context.Context, settings domain.Settings, garage GarageInfo, event outbox.Event, b BookingInfo, m lifecycleMail,
	data map[string]any,
) error {
	staff, err := uc.Staff.Recipients(ctx, event.GarageID, nil, permissionBookingWrite)
	if err != nil {
		return err
	}

	return uc.toStaff(ctx, settings, garage, staff, note{
		typ: m.typ, garageID: event.GarageID, customerID: b.CustomerID, entityType: entityBooking, entityID: b.ID,
		eventID: event.ID, template: m.template, data: data,
	})
}

func merge(base, extra map[string]any) map[string]any {
	out := cloneData(base)
	maps.Copy(out, extra)

	return out
}

// BookingReminder e-mails the customer of a confirmed booking that it starts
// within 24 hours (Release 14.2, FR-BKG-06). It is a call and not an event
// because the Booking module's reminder job owns the schedule. It reports whether
// the e-mail went out; when it did not (the garage switched the type off, its
// plan has no booking, the customer has no address or it is suppressed) the skip is
// logged with its reason, in the caller's transaction.
func (uc *NotificationUseCase) BookingReminder(ctx context.Context, garageID, bookingID string) (bool, error) {
	settings, garage, err := uc.settingsOf(ctx, garageID)
	if err != nil {
		return false, err
	}

	b, err := uc.Bookings.Get(ctx, garageID, bookingID)
	if err != nil {
		return false, err
	}

	customer := CustomerInfo{ID: b.CustomerID, Name: b.ContactName, Email: b.ContactEmail, Locale: b.Locale}

	return uc.toCustomer(ctx, settings, garage, customer, note{
		typ: domain.TypeBookingReminder, garageID: garageID, entityType: entityBooking, entityID: bookingID,
		template: mail.TemplateBookingReminder, data: bookingData(b, uc.BaseURL, garageID),
	})
}
