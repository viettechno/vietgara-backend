package handler

import (
	"github.com/viettechno/vietgara-backend/internal/booking/usecase"
	"github.com/viettechno/vietgara-backend/internal/platform/outbox"
)

// ConsumerName identifies this module's consumer in processed_events.
const ConsumerName = "booking"

// Subscribe registers the module's event consumers (Event Design Section 4): a
// customer whose data was erased takes the contact details of their bookings
// with them.
func Subscribe(bus outbox.Subscriber, processor *outbox.Processor, uc *usecase.UseCase) {
	bus.Subscribe("customer.anonymized", processor.Wrap(ConsumerName+"-anonymized", uc.HandleCustomerAnonymized))
}
