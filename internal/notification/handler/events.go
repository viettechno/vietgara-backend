// Package handler registers the Notification module's event consumers
// (FRD 3.14). It has no RPCs of its own -- every e-mail is triggered by
// consuming an event another module already publishes.
package handler

import (
	"github.com/viettechno/vietgara-backend/internal/notification/usecase"
	"github.com/viettechno/vietgara-backend/internal/platform/outbox"
)

// ConsumerName identifies this module's consumer in processed_events.
const ConsumerName = "notification"

// Subscribe registers the module's event consumers (Event Design Section
// 4, FR-NOT-04): a registration-confirmation e-mail once a user
// verifies its address, and a license renewal reminder ahead of a
// subscription's period end.
func Subscribe(bus outbox.Subscriber, processor *outbox.Processor, uc *usecase.NotificationUseCase) {
	bus.Subscribe("user.email_verified", processor.Wrap(ConsumerName, uc.HandleUserEmailVerified))
	bus.Subscribe("subscription.expiring_soon", processor.Wrap(ConsumerName, uc.HandleSubscriptionExpiringSoon))
	bus.Subscribe("subscription.status_changed", processor.Wrap(ConsumerName, uc.HandleSubscriptionStatusChanged))
	bus.Subscribe("subscription.payment_submitted", processor.Wrap(ConsumerName, uc.HandlePaymentSubmitted))
	bus.Subscribe("subscription.payment_approved", processor.Wrap(ConsumerName, uc.HandlePaymentApproved))
	bus.Subscribe("subscription.payment_rejected", processor.Wrap(ConsumerName, uc.HandlePaymentRejected))
	bus.Subscribe("subscription.payment_review_reminder", processor.Wrap(ConsumerName, uc.HandlePaymentReviewReminder))

	// The e-mails of a garage (Release 10.1, FR-NOT-05, FR-INV-04).
	bus.Subscribe("quote.approved", processor.Wrap(ConsumerName, uc.HandleQuoteDecided))
	bus.Subscribe("quote.rejected", processor.Wrap(ConsumerName, uc.HandleQuoteDecided))
	bus.Subscribe("repair_order.completed", processor.Wrap(ConsumerName, uc.HandleVehicleReady))
	bus.Subscribe("payment_voucher.issued", processor.Wrap(ConsumerName, uc.HandlePaymentReceived))
	bus.Subscribe("settlement.paid", processor.Wrap(ConsumerName, uc.HandleSettlementPaid))
	bus.Subscribe("stock.low", processor.Wrap(ConsumerName, uc.HandleStockLow))
	bus.Subscribe("customer.anonymized", processor.Wrap(ConsumerName+"-anonymized", uc.HandleCustomerAnonymized))

	// The booking e-mails (Release 14.1, FR-BKG-06, LLD 12.8).
	bus.Subscribe("booking.requested", processor.Wrap(ConsumerName+"-booking-requested", uc.HandleBookingRequested))
	bus.Subscribe("booking.confirmed", processor.Wrap(ConsumerName+"-booking-confirmed", uc.HandleBookingConfirmed))
	bus.Subscribe("booking.rejected", processor.Wrap(ConsumerName+"-booking-rejected", uc.HandleBookingRejected))

	// The lifecycle e-mails (Release 14.2): moved and cancelled, whoever acted.
	bus.Subscribe("booking.rescheduled", processor.Wrap(ConsumerName+"-booking-rescheduled", uc.HandleBookingRescheduled))
	bus.Subscribe("booking.cancelled", processor.Wrap(ConsumerName+"-booking-cancelled", uc.HandleBookingCancelled))
}
