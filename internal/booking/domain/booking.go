package domain

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Status is the state of a booking (LLD 12.5).
type Status string

// The statuses.
const (
	StatusPendingVerification Status = "pending_verification"
	StatusRequested           Status = "requested"
	StatusConfirmed           Status = "confirmed"
	StatusRejected            Status = "rejected"
	StatusArrived             Status = "arrived"
	StatusConverted           Status = "converted"
	StatusCancelled           Status = "cancelled"
	StatusNoShow              Status = "no_show"
)

// IsValid reports whether s is a defined status.
func (s Status) IsValid() bool {
	switch s {
	case StatusPendingVerification, StatusRequested, StatusConfirmed, StatusRejected,
		StatusArrived, StatusConverted, StatusCancelled, StatusNoShow:
		return true
	default:
		return false
	}
}

// Source is how a booking was made.
type Source string

// The sources.
const (
	SourcePublic Source = "public"
	SourceStaff  Source = "staff"
	SourceApp    Source = "app"
)

// Who changed a booking, for the cancelled_by column.
const (
	ByCustomer = "customer"
	ByStaff    = "staff"
)

// The documents a booking converts to (Release 14.2); the values of
// converted_to_type.
const (
	DocumentQuote       = "quote"
	DocumentRepairOrder = "repair_order"
)

// Placeholders that replace the personal data of an anonymized customer's
// bookings (PD-06).
const (
	AnonymizedName  = "Khách hàng đã ẩn danh"
	AnonymizedPlate = "ANON"
)

// Limits of a booking's fields.
const (
	MaxJobs               = 10
	MaxDescriptionLength  = 1000
	MaxReasonLength       = 500
	MaxContactNameLength  = 100
	MaxVehiclePlateLength = 20
	ReminderChannelEmail  = "email"
	ReminderChannelNone   = "none"
	defaultLocale         = "vi"
)

// Booking is one appointment (FR-BKG-05). Times are UTC instants; the garage's
// time zone drives only how they are read.
type Booking struct {
	ID       string
	GarageID string
	Status   Status
	Source   Source
	StartsAt time.Time
	EndsAt   time.Time
	// CustomerID and VehicleID are nil only while a public booking waits for
	// its e-mail to be verified (Release 14.1), or for a vehicle not known.
	CustomerID   *string
	VehicleID    *string
	ContactName  string
	ContactEmail *string
	ContactPhone *string
	// ContactHash is the HMAC of the normalized e-mail, the key of the abuse
	// limits (Release 14.1).
	ContactHash   []byte
	VehiclePlate  string
	JobIDs        []string
	Description   string
	HoldExpiresAt *time.Time
	Locale        string
	ConfirmedAt   *time.Time
	ArrivedAt     *time.Time
	// ReminderSentAt is set by the reminder job (Release 14.2) and cleared by
	// a reschedule.
	ReminderSentAt *time.Time
	RescheduledAt  *time.Time
	CancelledBy    *string
	StatusReason   *string
	// ConvertedToType and ConvertedToID link the quote or repair order the
	// booking became (Release 14.2).
	ConvertedToType *string
	ConvertedToID   *string
	// PhoneConflictCustomerID is the customer that owns the phone a public
	// customer typed, which was not attached to the booking's own customer: staff
	// decide (Release 14.1, D7, D35).
	PhoneConflictCustomerID *string
	// BayID is the bay the booking holds over its interval, and TechnicianID the
	// staff member who does the work (Release 14.3); either may be nil.
	BayID        *string
	TechnicianID *string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// ReminderChannel is how the contact receives notices: by e-mail when it has an
// address, otherwise not at all.
func (b *Booking) ReminderChannel() string {
	if b.ContactEmail != nil && *b.ContactEmail != "" {
		return ReminderChannelEmail
	}

	return ReminderChannelNone
}

// CheckDescription trims and bounds a description.
func CheckDescription(v string) (string, error) {
	v = strings.TrimSpace(v)
	if utf8.RuneCountInString(v) > MaxDescriptionLength {
		return "", tooLong("description", MaxDescriptionLength)
	}

	return v, nil
}

// CheckReason trims and bounds the reason of a rejection or cancellation.
func CheckReason(v string, mustHave bool) (string, error) {
	v = strings.TrimSpace(v)

	switch {
	case v == "" && mustHave:
		return "", required("reason", "reason is required")
	case utf8.RuneCountInString(v) > MaxReasonLength:
		return "", tooLong("reason", MaxReasonLength)
	}

	return v, nil
}

// CheckJobIDs de-duplicates the jobs, keeping their order, and checks there are
// from 1 to 10.
func CheckJobIDs(ids []string) ([]string, error) {
	seen := make(map[string]bool, len(ids))
	out := make([]string, 0, len(ids))

	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}

	if len(out) == 0 || len(out) > MaxJobs {
		return nil, invalid("jobIds", fmt.Sprintf("a booking has from 1 to %d jobs", MaxJobs))
	}

	return out, nil
}

// transitionError says why the action does not fit the booking.
func (b *Booking) transitionError(action string) error {
	return fmt.Errorf("%w: cannot %s a %s booking", ErrInvalidTransition, action, b.Status)
}

// Confirm moves a requested booking to confirmed.
func (b *Booking) Confirm(now time.Time) error {
	if b.Status != StatusRequested {
		return b.transitionError("confirm")
	}

	b.Status, b.ConfirmedAt = StatusConfirmed, &now

	return nil
}

// Reject moves a requested booking to rejected, with the reason.
func (b *Booking) Reject(reason string) error {
	if b.Status != StatusRequested {
		return b.transitionError("reject")
	}

	b.Status, b.StatusReason = StatusRejected, &reason

	return nil
}

// MarkArrived moves a confirmed booking to arrived.
func (b *Booking) MarkArrived(now time.Time) error {
	if b.Status != StatusConfirmed {
		return b.transitionError("mark as arrived")
	}

	b.Status, b.ArrivedAt = StatusArrived, &now

	return nil
}

// MarkNoShow moves a confirmed booking to no_show once its start has passed.
func (b *Booking) MarkNoShow(now time.Time) error {
	if b.Status != StatusConfirmed {
		return b.transitionError("mark as no-show")
	}

	if now.Before(b.StartsAt) {
		return fmt.Errorf("%w: the booking has not started", ErrInvalidTransition)
	}

	b.Status = StatusNoShow

	return nil
}

// Cancel moves a requested or confirmed booking to cancelled; by is ByCustomer
// or ByStaff.
func (b *Booking) Cancel(by, reason string) error {
	if b.Status != StatusRequested && b.Status != StatusConfirmed {
		return b.transitionError("cancel")
	}

	b.Status, b.CancelledBy = StatusCancelled, &by

	if reason != "" {
		b.StatusReason = &reason
	}

	return nil
}

// CheckReschedulable returns ErrInvalidTransition unless the booking is
// requested or confirmed, the states staff may move it from.
func (b *Booking) CheckReschedulable() error {
	if b.Status != StatusRequested && b.Status != StatusConfirmed {
		return b.transitionError("reschedule")
	}

	return nil
}

// Reschedule moves a requested or confirmed booking to another interval and
// keeps its status. The reminder is decided again for the new time (D27).
func (b *Booking) Reschedule(start, end, now time.Time) error {
	if err := b.CheckReschedulable(); err != nil {
		return err
	}

	b.StartsAt, b.EndsAt = start, end
	b.RescheduledAt, b.ReminderSentAt = &now, nil

	return nil
}

// CheckCustomerChange returns what stops a customer from moving or cancelling
// the booking at now: ErrInvalidTransition unless it is requested or confirmed,
// and ErrCancelWindowClosed once now is within window of the start (LLD 12.5).
func (b *Booking) CheckCustomerChange(now time.Time, window time.Duration) error {
	if err := b.CheckReschedulable(); err != nil {
		return err
	}

	if !now.Before(b.StartsAt.Add(-window)) {
		return ErrCancelWindowClosed
	}

	return nil
}

// RescheduleByCustomer moves the booking for its customer. A confirmed booking
// goes back to requested unless the garage confirms by itself (D9); a requested
// one stays requested.
func (b *Booking) RescheduleByCustomer(start, end, now time.Time, staysConfirmed bool) error {
	if err := b.Reschedule(start, end, now); err != nil {
		return err
	}

	if b.Status == StatusConfirmed && !staysConfirmed {
		b.Status = StatusRequested
	}

	return nil
}

// CheckConvertible returns ErrAlreadyConverted for a converted booking and
// ErrInvalidTransition unless the booking is confirmed or arrived (D8).
func (b *Booking) CheckConvertible() error {
	if b.Status == StatusConverted {
		return ErrAlreadyConverted
	}

	if b.Status != StatusConfirmed && b.Status != StatusArrived {
		return b.transitionError("convert")
	}

	return nil
}

// Convert turns a confirmed or arrived booking into the quote or repair order
// documentID (FR-BKG-07, D8). A confirmed booking arrives with it, so arrived_at
// is set.
func (b *Booking) Convert(documentType, documentID string, now time.Time) error {
	if err := b.CheckConvertible(); err != nil {
		return err
	}

	if b.Status == StatusConfirmed {
		b.ArrivedAt = &now
	}

	b.Status, b.ConvertedToType, b.ConvertedToID = StatusConverted, &documentType, &documentID

	return nil
}

// ReminderWindow is how long before its start a booking is reminded.
const ReminderWindow = 24 * time.Hour

// ReminderDue reports whether the booking gets its reminder at now (FR-BKG-06,
// D13, D27): confirmed, starting within the next 24 hours, not reminded yet, and
// confirmed or moved at least 24 hours before its start. A booking confirmed or
// moved within 24 hours of its start has just had its confirmation or its
// reschedule e-mail, so it gets no reminder.
func (b *Booking) ReminderDue(now time.Time) bool {
	if b.Status != StatusConfirmed || b.ReminderSentAt != nil || b.ConfirmedAt == nil {
		return false
	}

	if !b.StartsAt.After(now) || b.StartsAt.After(now.Add(ReminderWindow)) {
		return false
	}

	last := *b.ConfirmedAt
	if b.RescheduledAt != nil && b.RescheduledAt.After(last) {
		last = *b.RescheduledAt
	}

	return !last.After(b.StartsAt.Add(-ReminderWindow))
}

// NewStaffBooking returns a confirmed booking made by staff.
func NewStaffBooking(id, garageID string, start, end, now time.Time) *Booking {
	return &Booking{
		ID: id, GarageID: garageID, Status: StatusConfirmed, Source: SourceStaff, StartsAt: start, EndsAt: end,
		Locale: defaultLocale, ConfirmedAt: &now, CreatedAt: now, UpdatedAt: now,
	}
}
