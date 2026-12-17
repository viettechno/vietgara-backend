package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"time"

	"github.com/viettechno/vietgara-backend/internal/notification/domain"
	"github.com/viettechno/vietgara-backend/internal/platform/access"
	"github.com/viettechno/vietgara-backend/internal/platform/mail"
	"github.com/viettechno/vietgara-backend/internal/platform/outbox"
)

// permissionBookingWrite is held by the staff who handle bookings.
var permissionBookingWrite = string(access.BookingWrite)

// entityBooking is the entity type of the log rows of a booking's e-mails.
const entityBooking = "booking"

// originPublicVerify is the origin of a booking.confirmed that a public
// verification produced on its own (the garage auto-confirms).
const originPublicVerify = "public_verify"

// BookingCodeRequest is the verification e-mail of a public booking.
type BookingCodeRequest struct {
	GarageID  string
	BookingID string
	Name      string
	Email     string
	Locale    string
	Code      string
	// Minutes is how long the code is valid.
	Minutes int
}

// SendBookingCode e-mails the code that verifies a public booking, in process
// when the code is issued (LLD 12.8, D16): the platform sender with the garage's
// name and reply-to. It is essential and never switchable. An error means the
// e-mail did not go out.
func (uc *NotificationUseCase) SendBookingCode(ctx context.Context, req BookingCodeRequest) error {
	settings, garage, err := uc.settingsOf(ctx, req.GarageID)
	if err != nil {
		return err
	}

	sent, err := uc.deliver(ctx, settings, garage, note{
		typ: domain.TypeBookingCode, garageID: req.GarageID, entityType: entityBooking, entityID: req.BookingID,
		template: mail.TemplateBookingCode,
		data:     map[string]any{keyName: req.Name, "Code": req.Code, "Minutes": req.Minutes, "GarageName": garage.Name},
	}, recipient{name: req.Name, email: req.Email, locale: req.Locale}, nil)
	if err != nil {
		return err
	}

	if !sent {
		return ErrNotDelivered
	}

	return nil
}

// BookingCodeDeliverable reports whether the address can receive the code, that
// is, is not suppressed. It sends nothing, so that a booking can be refused
// before it commits; SendBookingCode still checks at the send.
func (uc *NotificationUseCase) BookingCodeDeliverable(ctx context.Context, email string) (bool, error) {
	suppressed, err := uc.Suppressions.Suppressed(ctx, email)
	if err != nil {
		return false, err
	}

	return !suppressed, nil
}

// ErrNotDelivered is returned by SendBookingCode when the address cannot receive
// e-mail (it bounced for good or complained): the visitor must be told, not left
// waiting for a code.
var ErrNotDelivered = errors.New("the address cannot receive e-mail")

type bookingPayload struct {
	BookingID string `json:"booking_id"`
	Origin    string `json:"origin"`
}

// HandleBookingRequested tells the customer that their request was received, and
// the staff who handle bookings, and the owner, that a request waits for them
// (FR-BKG-06, D26).
func (uc *NotificationUseCase) HandleBookingRequested(ctx context.Context, event outbox.Event) error {
	return uc.handleBooking(ctx, event, domain.TypeBookingReceived, mail.TemplateBookingReceived, true, false)
}

// HandleBookingConfirmed tells the customer that their booking is confirmed, and,
// when it confirmed itself after a public verification, the staff, who would
// otherwise not hear of it (D34).
func (uc *NotificationUseCase) HandleBookingConfirmed(ctx context.Context, event outbox.Event) error {
	return uc.handleBooking(ctx, event, domain.TypeBookingConfirmed, mail.TemplateBookingConfirmed, false, true)
}

// HandleBookingRejected tells the customer that their request was rejected. The
// reason is free text and stays out of the event and the e-mail (D30).
func (uc *NotificationUseCase) HandleBookingRejected(ctx context.Context, event outbox.Event) error {
	return uc.handleBooking(ctx, event, domain.TypeBookingRejected, mail.TemplateBookingRejected, false, false)
}

// handleBooking sends the customer's e-mail of typ and, when staffAlways, or when
// staffOnPublic and the event came from a public verification, the staff notice.
func (uc *NotificationUseCase) handleBooking(
	ctx context.Context, event outbox.Event, typ domain.Type, template string, staffAlways, staffOnPublic bool,
) error {
	var p bookingPayload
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

		data := bookingData(b, uc.BaseURL, event.GarageID)

		customer := CustomerInfo{ID: b.CustomerID, Name: b.ContactName, Email: b.ContactEmail, Locale: b.Locale}

		_, customerErr := uc.toCustomer(ctx, settings, garage, customer, note{
			typ: typ, garageID: event.GarageID, entityType: entityBooking, entityID: p.BookingID, eventID: event.ID,
			template: template, data: cloneData(data),
		})

		var staffErr error

		if staffAlways || (staffOnPublic && p.Origin == originPublicVerify) {
			staffErr = uc.bookingStaff(ctx, settings, garage, event, p.BookingID, b, data, !staffAlways)
		}

		return errors.Join(customerErr, staffErr)
	})
}

// bookingStaff tells the owner and the staff who handle bookings.
func (uc *NotificationUseCase) bookingStaff(
	ctx context.Context, settings domain.Settings, garage GarageInfo, event outbox.Event, bookingID string, b BookingInfo,
	data map[string]any, confirmed bool,
) error {
	staff, err := uc.Staff.Recipients(ctx, event.GarageID, nil, permissionBookingWrite)
	if err != nil {
		return err
	}

	data = cloneData(data)
	data["Confirmed"] = confirmed
	// The template also serves a customer's move (Release 14.2).
	data["Moved"] = false

	return uc.toStaff(ctx, settings, garage, staff, note{
		typ: domain.TypeBookingNewStaff, garageID: event.GarageID, customerID: b.CustomerID, entityType: entityBooking, entityID: bookingID,
		eventID: event.ID, template: mail.TemplateBookingNewStaff, data: data,
	})
}

// bookingData is what the booking e-mails say of a booking: when, which vehicle
// and jobs, and the link to manage it.
func bookingData(b BookingInfo, baseURL, garageID string) map[string]any {
	base := strings.TrimSuffix(baseURL, "/")

	return map[string]any{
		"ContactName": b.ContactName, keyVehiclePlate: b.VehiclePlate,
		"When": formatWhen(b.StartsAt, b.Timezone, b.Locale), "Jobs": strings.Join(b.JobNames, ", "),
		"ManageURL": base + "/b/m#" + b.ManageToken, "BookingsURL": base + "/garages/" + garageID + "/bookings",
	}
}

func cloneData(m map[string]any) map[string]any {
	out := make(map[string]any, len(m)+4)
	maps.Copy(out, m)

	return out
}

// formatWhen writes a time in the garage's zone, with the zone's label, so that
// "9:00 (Vietnam time)" reads the same whatever the reader's clock (D48).
func formatWhen(t time.Time, timezone, locale string) string {
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		loc = time.UTC
	}

	label := loc.String()

	if label == "Asia/Ho_Chi_Minh" {
		label = "giờ Việt Nam"
		if locale == mail.LocaleEN {
			label = "Vietnam time"
		}
	}

	local := t.In(loc)

	if locale == mail.LocaleEN {
		return local.Format("Mon 02/01/2006 15:04") + " (" + label + ")"
	}

	return local.Format("15:04 02/01/2006") + " (" + label + ")"
}
