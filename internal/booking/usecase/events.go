package usecase

import (
	"context"
	"time"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
)

// The events of Releases 14.1 and 14.2 (Event Design Section 4.1). Their
// payloads carry identifiers, status, times and the actor, never contact data,
// the manage token or free text such as a reason (D30).
const (
	EventRequested   = "booking.requested"
	EventConfirmed   = "booking.confirmed"
	EventRejected    = "booking.rejected"
	EventRescheduled = "booking.rescheduled"
	EventCancelled   = "booking.cancelled"
	EventNoShow      = "booking.no_show"
	EventConverted   = "booking.converted"
)

// The origin of a booking.confirmed event.
const (
	// OriginPublicVerify: the garage confirms on its own once a public booking is
	// verified.
	OriginPublicVerify = "public_verify"
	// OriginStaff: staff confirmed a request or made a booking by hand.
	OriginStaff = "staff"
)

type requestedPayload struct {
	BookingID string    `json:"booking_id"`
	GarageID  string    `json:"garage_id"`
	Status    string    `json:"status"`
	StartsAt  time.Time `json:"starts_at"`
	EndsAt    time.Time `json:"ends_at"`
	Source    string    `json:"source"`
}

type confirmedPayload struct {
	BookingID string    `json:"booking_id"`
	GarageID  string    `json:"garage_id"`
	Status    string    `json:"status"`
	StartsAt  time.Time `json:"starts_at"`
	EndsAt    time.Time `json:"ends_at"`
	Origin    string    `json:"origin"`
}

type rescheduledPayload struct {
	BookingID        string    `json:"booking_id"`
	GarageID         string    `json:"garage_id"`
	Status           string    `json:"status"`
	PreviousStartsAt time.Time `json:"previous_starts_at"`
	StartsAt         time.Time `json:"starts_at"`
	EndsAt           time.Time `json:"ends_at"`
	ChangedBy        string    `json:"changed_by"`
	// BayChanged and TechnicianChanged say that the move changed the booking's bay
	// or technician (Release 14.3). The payload carries no ids of people.
	BayChanged        bool `json:"bay_changed"`
	TechnicianChanged bool `json:"technician_changed"`
}

type cancelledPayload struct {
	BookingID   string `json:"booking_id"`
	GarageID    string `json:"garage_id"`
	Status      string `json:"status"`
	CancelledBy string `json:"cancelled_by"`
}

type noShowPayload struct {
	BookingID string    `json:"booking_id"`
	GarageID  string    `json:"garage_id"`
	Status    string    `json:"status"`
	StartsAt  time.Time `json:"starts_at"`
}

type convertedPayload struct {
	BookingID       string `json:"booking_id"`
	GarageID        string `json:"garage_id"`
	Status          string `json:"status"`
	ConvertedToType string `json:"converted_to_type"`
	ConvertedToID   string `json:"converted_to_id"`
}

type rejectedPayload struct {
	BookingID string `json:"booking_id"`
	GarageID  string `json:"garage_id"`
	Status    string `json:"status"`
}

// publish writes the event of a booking in the caller's transaction. userID is
// the staff member who acted, empty for the public flow.
func (uc *UseCase) publish(ctx context.Context, eventType, userID, origin string, b *domain.Booking) error {
	var payload any

	switch eventType {
	case EventRequested:
		payload = requestedPayload{
			BookingID: b.ID, GarageID: b.GarageID, Status: string(b.Status), StartsAt: b.StartsAt, EndsAt: b.EndsAt, Source: string(b.Source),
		}
	case EventConfirmed:
		payload = confirmedPayload{
			BookingID: b.ID, GarageID: b.GarageID, Status: string(b.Status), StartsAt: b.StartsAt, EndsAt: b.EndsAt, Origin: origin,
		}
	case EventCancelled:
		payload = cancelledPayload{BookingID: b.ID, GarageID: b.GarageID, Status: string(b.Status), CancelledBy: derefString(b.CancelledBy)}
	case EventNoShow:
		payload = noShowPayload{BookingID: b.ID, GarageID: b.GarageID, Status: string(b.Status), StartsAt: b.StartsAt}
	case EventConverted:
		payload = convertedPayload{
			BookingID: b.ID, GarageID: b.GarageID, Status: string(b.Status),
			ConvertedToType: derefString(b.ConvertedToType), ConvertedToID: derefString(b.ConvertedToID),
		}
	default:
		payload = rejectedPayload{BookingID: b.ID, GarageID: b.GarageID, Status: string(b.Status)}
	}

	return uc.emit(ctx, eventType, b.GarageID, userID, payload)
}

// publishRescheduled writes booking.rescheduled: previous is the start before
// the move, changedBy is domain.ByCustomer or domain.ByStaff, and changes says
// whether the bay or the technician changed with it.
func (uc *UseCase) publishRescheduled(
	ctx context.Context, userID, changedBy string, previous time.Time, b *domain.Booking, changes resourceChanges,
) error {
	return uc.emit(ctx, EventRescheduled, b.GarageID, userID, rescheduledPayload{
		BookingID: b.ID, GarageID: b.GarageID, Status: string(b.Status), PreviousStartsAt: previous.UTC(),
		StartsAt: b.StartsAt.UTC(), EndsAt: b.EndsAt.UTC(), ChangedBy: changedBy,
		BayChanged: changes.bay, TechnicianChanged: changes.technician,
	})
}

func (uc *UseCase) emit(ctx context.Context, eventType, garageID, userID string, payload any) error {
	if err := uc.events.Publish(ctx, eventType, garageID, userID, payload); err != nil {
		return toAppError("publish "+eventType, err)
	}

	return nil
}
