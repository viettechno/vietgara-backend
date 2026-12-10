package usecase

import (
	"context"
	"time"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
)

// The events of Release 14.1 (Event Design Section 4.1). Their payloads carry
// identifiers, status, times and the actor, never contact data, the manage token
// or free text (D30).
const (
	EventRequested = "booking.requested"
	EventConfirmed = "booking.confirmed"
	EventRejected  = "booking.rejected"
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
	default:
		payload = rejectedPayload{BookingID: b.ID, GarageID: b.GarageID, Status: string(b.Status)}
	}

	if err := uc.events.Publish(ctx, eventType, b.GarageID, userID, payload); err != nil {
		return toAppError("publish "+eventType, err)
	}

	return nil
}
