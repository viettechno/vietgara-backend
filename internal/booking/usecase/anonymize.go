package usecase

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/viettechno/vietgara-backend/internal/platform/outbox"
)

// HandleCustomerAnonymized is the customer.anonymized consumer: the contact
// details, the plate and the description that the customer's bookings copied
// are replaced with placeholders, and the photos their customer added are deleted
// (PD-06, FR-CUS-05, D43). It is idempotent.
func (uc *UseCase) HandleCustomerAnonymized(ctx context.Context, event outbox.Event) error {
	var p struct {
		CustomerID string `json:"customer_id"`
	}

	if err := json.Unmarshal(event.Data, &p); err != nil || p.CustomerID == "" || event.GarageID == "" {
		slog.Error("booking: dropped a malformed customer.anonymized event", "event_id", event.ID, "error", err)

		return nil
	}

	ids, err := uc.repo.BookingIDsOfCustomer(ctx, event.GarageID, p.CustomerID)
	if err != nil {
		return err
	}

	if err := uc.photos.Delete(ctx, event.GarageID, ids); err != nil {
		return err
	}

	return uc.repo.AnonymizeCustomer(ctx, event.GarageID, p.CustomerID)
}
