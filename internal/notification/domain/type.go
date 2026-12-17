package domain

import "slices"

// Type is one e-mail a garage can switch off (FR-NOT-05, FR-INV-04).
type Type string

// The notification types.
const (
	TypeQuoteReady        Type = "quote_ready"
	TypeQuoteDecided      Type = "quote_decided"
	TypeVehicleReady      Type = "vehicle_ready"
	TypePaymentReceived   Type = "payment_received"
	TypeSettlementReceipt Type = "settlement_receipt"
	TypeSettlementPaid    Type = "settlement_paid"
	TypeLowStock          Type = "low_stock"
	// TypePaymentReminder reminds a customer of an overdue settlement (Release
	// 11.0, FR-REC-03).
	TypePaymentReminder Type = "payment_reminder"
	// TypePurchaseOrder is a purchase order e-mailed to a supplier (Release
	// 11.0, FR-INV-16). It is logged but never a setting: it is not in
	// AllTypes, and the garage cannot switch it off.
	TypePurchaseOrder Type = "purchase_order"
	// TypeBookingCode is the verification code of a public booking, sent in
	// process (Release 14.1, FR-BKG-04). Logged but never a setting: it is not in
	// AllTypes, and a garage cannot switch it off, since the customer cannot
	// book without it.
	TypeBookingCode Type = "booking_code"
	// TypeBookingReceived, TypeBookingConfirmed and TypeBookingRejected tell the
	// customer how their booking went (FR-BKG-06); TypeBookingNewStaff tells staff
	// with booking.write, and the owner, of a new request or of a public booking
	// that confirmed itself (LLD 12.8).
	TypeBookingReceived  Type = "booking_received"
	TypeBookingConfirmed Type = "booking_confirmed"
	TypeBookingRejected  Type = "booking_rejected"
	TypeBookingNewStaff  Type = "booking_new_staff"
	// TypeBookingRescheduled and TypeBookingCancelled tell the customer that their
	// booking was moved or cancelled, whoever did it; TypeBookingReminder is the
	// reminder 24 hours before the slot; TypeBookingCancelledStaff tells staff
	// with booking.write, and the owner, that a customer cancelled (Release 14.2,
	// LLD 12.8, D32).
	TypeBookingRescheduled    Type = "booking_rescheduled"
	TypeBookingCancelled      Type = "booking_cancelled"
	TypeBookingReminder       Type = "booking_reminder"
	TypeBookingCancelledStaff Type = "booking_cancelled_staff"
)

// AllTypes lists the types in the order the settings show them.
var AllTypes = []Type{
	TypeQuoteReady, TypeQuoteDecided, TypeVehicleReady, TypePaymentReceived,
	TypeSettlementReceipt, TypeSettlementPaid, TypeLowStock, TypePaymentReminder,
	TypeBookingReceived, TypeBookingConfirmed, TypeBookingRejected, TypeBookingNewStaff,
	TypeBookingRescheduled, TypeBookingCancelled, TypeBookingReminder, TypeBookingCancelledStaff,
}

// Audience is who an e-mail is for.
type Audience string

// The audiences.
const (
	AudienceCustomer Audience = "customer"
	AudienceStaff    Audience = "staff"
)

// Valid reports whether t is a known type.
func (t Type) Valid() bool { return slices.Contains(AllTypes, t) }

// Audience is who receives the type.
func (t Type) Audience() Audience {
	if slices.Contains([]Type{
		TypeQuoteReady, TypeVehicleReady, TypePaymentReceived, TypeSettlementReceipt, TypePaymentReminder,
		TypeBookingCode, TypeBookingReceived, TypeBookingConfirmed, TypeBookingRejected,
		TypeBookingRescheduled, TypeBookingCancelled, TypeBookingReminder,
	}, t) {
		return AudienceCustomer
	}

	return AudienceStaff
}

// Essential e-mails carry what the customer needs to act (the approval
// link, the receipt, the booking they asked for) and ignore a customer's
// opt-out. A garage can still switch them off, except the booking code.
func (t Type) Essential() bool {
	return slices.Contains([]Type{
		TypeQuoteReady, TypeSettlementReceipt, TypeBookingCode, TypeBookingReceived, TypeBookingConfirmed, TypeBookingRejected,
		TypeBookingRescheduled, TypeBookingCancelled, TypeBookingReminder,
	}, t)
}

// MaxSenderNameLength is the longest sender name a garage may set.
const MaxSenderNameLength = 100

// Settings are a garage's e-mail choices. A garage with no settings sends
// every type under the garage's name.
type Settings struct {
	// SenderName is the display name of the sender; empty means the garage's
	// name.
	SenderName string
	// Off holds the types the garage switched off.
	Off map[Type]bool
}

// Enabled reports whether the garage sends t.
func (s Settings) Enabled(t Type) bool { return !s.Off[t] }
