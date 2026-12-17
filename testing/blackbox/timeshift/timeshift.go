// Package timeshift moves stored dates so that time-dependent rules can be
// checked without waiting days: the SQL helpers H1 to H6 of the E2E
// scenarios' README (section 3.4). They are setup only; every expected
// result is still read through the public API or the test inbox. They need
// direct database access, so they run on the stubbed target and skip
// elsewhere.
package timeshift

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/viettechno/vietgara-backend/testing/blackbox/env"
)

var errNoRows = errors.New("no row matched")

// EndPeriod is H1: the owner's current period (trial or paid) ended one
// minute ago. The expiry job then makes the subscription past due.
func EndPeriod(tb testing.TB, ownerEmail string) {
	tb.Helper()

	exec(tb, `UPDATE subscriptions SET current_period_end = now() - interval '1 minute'
		WHERE user_id = (SELECT id FROM users WHERE email = $1)`, ownerEmail)
}

// EndGrace is H2: the grace period ended one minute ago. The expiry job
// then suspends the subscription.
func EndGrace(tb testing.TB, ownerEmail string) {
	tb.Helper()

	exec(tb, `UPDATE subscriptions SET grace_period_end = now() - interval '1 minute'
		WHERE user_id = (SELECT id FROM users WHERE email = $1)`, ownerEmail)
}

// ExpireSoon is H3: the period ends in three days and the reminder state
// is cleared, so the expiry job sends the "expiring soon" reminder.
func ExpireSoon(tb testing.TB, ownerEmail string) {
	tb.Helper()

	exec(tb, `UPDATE subscriptions SET current_period_end = now() + interval '3 days', reminder_period_end = NULL
		WHERE user_id = (SELECT id FROM users WHERE email = $1)`, ownerEmail)
}

// ExpireInvitation is H4: the invitee's pending invitation expired one
// minute ago.
func ExpireInvitation(tb testing.TB, inviteeEmail string) {
	tb.Helper()

	exec(tb, `UPDATE staff_invitations SET expires_at = now() - interval '1 minute'
		WHERE status = 'pending' AND user_id = (SELECT id FROM users WHERE email = $1)`, inviteeEmail)
}

// ExpireGrant is H5: the staff member's approved support grant ran out one
// minute ago.
func ExpireGrant(tb testing.TB, staffEmail string) {
	tb.Helper()

	exec(tb, `UPDATE support_access_grants SET expires_at = now() - interval '1 minute'
		WHERE approved_at IS NOT NULL AND revoked_at IS NULL
		AND staff_user_id = (SELECT id FROM users WHERE email = $1)`, staffEmail)
}

// AgeRequest is H6: the staff member's support request has waited eight
// days for the owner, a day longer than a request lives.
func AgeRequest(tb testing.TB, staffEmail string) {
	tb.Helper()

	exec(tb, `UPDATE support_access_grants SET requested_at = now() - interval '8 days'
		WHERE approved_at IS NULL AND revoked_at IS NULL
		AND staff_user_id = (SELECT id FROM users WHERE email = $1)`, staffEmail)
}

// ExpireCredit is the credit helper: everything that is left of the owner's
// account credit lapsed one minute ago. The expiry job then writes the
// "expired" entry.
func ExpireCredit(tb testing.TB, ownerEmail string) {
	tb.Helper()

	exec(tb, `UPDATE credit_ledger SET expires_at = now() - interval '1 minute'
		WHERE remaining > 0 AND user_id = (SELECT id FROM users WHERE email = $1)`, ownerEmail)
}

// AgeReceivable is the receivable helper: the due date of the receivable of
// the settlement moves to a number of days in the past (garage time is not needed: the
// date is compared with today in the garage's zone, so a day more or less
// at midnight does not matter to the offsets the scenarios use). The reminder
// job then finds it overdue.
func AgeReceivable(tb testing.TB, settlementID string, days int) {
	tb.Helper()

	exec(tb, `UPDATE receivables SET due_date = (now() AT TIME ZONE 'Asia/Ho_Chi_Minh')::date - ($2::int)
		WHERE settlement_id = $1::uuid`, settlementID, days)
}

// AgeLedger moves every ledger entry of the receivable of the settlement a
// number of days into the past, as if the settlement had been issued and paid
// before the period a reconciliation looks at.
func AgeLedger(tb testing.TB, settlementID string, days int) {
	tb.Helper()

	exec(tb, `UPDATE receivable_entries SET occurred_at = occurred_at - ($2::int * interval '1 day')
		WHERE receivable_id IN (SELECT id FROM receivables WHERE settlement_id = $1::uuid)`, settlementID, days)
}

// DropReceivable deletes the receivable of the settlement, with its ledger and
// reminders, as when its event was lost.
func DropReceivable(tb testing.TB, settlementID string) {
	tb.Helper()

	exec(tb, `DELETE FROM receivables WHERE settlement_id = $1::uuid`, settlementID)
}

// ClearReceivableCustomer removes the customer from the receivable of the
// settlement, as when the customer could not be found.
func ClearReceivableCustomer(tb testing.TB, settlementID string) {
	tb.Helper()

	exec(tb, `UPDATE receivables SET customer_id = NULL WHERE settlement_id = $1::uuid`, settlementID)
}

func exec(tb testing.TB, sql string, args ...any) {
	tb.Helper()

	cfg := env.Get(tb)
	if cfg.DatabaseURL == "" {
		tb.Skipf("needs direct database access to move stored dates (stubbed target only); running against %s", cfg.Target)
	}

	ctx := context.Background()

	conn, err := pgx.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		tb.Fatalf("connect to the stubbed database (BLACKBOX_DATABASE_URL): %v", err)
	}

	defer func() { _ = conn.Close(ctx) }()

	tag, err := conn.Exec(ctx, sql, args...)
	if err != nil {
		tb.Fatalf("shift time for %v: %v", args, err)
	}

	if tag.RowsAffected() == 0 {
		tb.Fatalf("shift time for %v: %v", args, fmt.Errorf("%w", errNoRows))
	}
}

// ExpireDataRequestLink moves the expiry of the waiting personal-data requests
// of an address back by a day, so that their e-mailed links have expired.
func ExpireDataRequestLink(tb testing.TB, email string) {
	tb.Helper()

	exec(tb, `UPDATE data_request_confirmations SET expires_at = now() - interval '1 hour' WHERE lower(email) = lower($1)`, email)
}

// BookingRequested turns a booking into one that waits for staff, as the public
// page makes one (Release 14.1): staff bookings start confirmed, so until then
// the confirm and reject scenarios need this setup.
func BookingRequested(tb testing.TB, bookingID string) {
	tb.Helper()

	exec(tb, `UPDATE bookings SET status = 'requested', confirmed_at = NULL WHERE id = $1::uuid`, bookingID)
}

// BookingStartedAgo moves a booking so that it started two hours ago and ended
// one hour ago (BH3): staff can mark a booking as a no-show only after its start.
func BookingStartedAgo(tb testing.TB, bookingID string) {
	tb.Helper()

	exec(tb, `UPDATE bookings SET starts_at = now() - interval '2 hours', ends_at = now() - interval '1 hour' WHERE id = $1::uuid`, bookingID)
}

// BookingStartsIn is the clock helper BH2: the booking starts in the given number
// of minutes and lasts an hour. It moves the start only, so a booking can be set
// inside the cancellation window, or inside the 24 hours the reminder looks at.
func BookingStartsIn(tb testing.TB, bookingID string, minutes int) {
	tb.Helper()

	exec(tb, `UPDATE bookings SET starts_at = now() + ($2::int * interval '1 minute'),
		ends_at = now() + ($2::int * interval '1 minute') + interval '1 hour' WHERE id = $1::uuid`, bookingID, minutes)
}

// BookingConfirmedAgo is the clock helper BH4: the booking was confirmed the given
// number of hours ago and has never been moved or reminded, so the reminder rule
// of D13 and D27 reads it as long settled.
func BookingConfirmedAgo(tb testing.TB, bookingID string, hours int) {
	tb.Helper()

	exec(tb, `UPDATE bookings SET confirmed_at = now() - ($2::int * interval '1 hour'), rescheduled_at = NULL, reminder_sent_at = NULL
		WHERE id = $1::uuid`, bookingID, hours)
}

// BookingsInDatabase counts the bookings of a garage, for a scenario that checks
// a refused request left nothing behind.
func BookingsInDatabase(tb testing.TB, garageID string) int {
	tb.Helper()

	cfg := env.Get(tb)
	if cfg.DatabaseURL == "" {
		tb.Skipf("needs direct database access (stubbed target only); running against %s", cfg.Target)
	}

	ctx := context.Background()

	conn, err := pgx.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		tb.Fatalf("connect to the stubbed database (BLACKBOX_DATABASE_URL): %v", err)
	}

	defer func() { _ = conn.Close(ctx) }()

	var n int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM bookings WHERE garage_id = $1::uuid`, garageID).Scan(&n); err != nil {
		tb.Fatalf("count bookings of %s: %v", garageID, err)
	}

	return n
}

// BookingHoldEnded is the clock helper BH1: the hold of an unverified booking
// ended minutes ago, so it no longer holds its slot.
func BookingHoldEnded(tb testing.TB, bookingID string) {
	tb.Helper()

	exec(tb, `UPDATE bookings SET hold_expires_at = now() - interval '1 minute' WHERE id = $1::uuid AND status = 'pending_verification'`, bookingID)
}

// BookingHoldEndedAgo moves the end of the hold of an unverified booking
// to the given number of hours ago: the cleanup job deletes it once an hour
// has passed.
func BookingHoldEndedAgo(tb testing.TB, bookingID string, hours int) {
	tb.Helper()

	exec(tb, `UPDATE bookings SET hold_expires_at = now() - ($2::int * interval '1 hour')
		WHERE id = $1::uuid AND status = 'pending_verification'`, bookingID, hours)
}

// BookingExists reports whether the booking is still in the database: the
// cleanup of unverified bookings has no API to read.
func BookingExists(tb testing.TB, bookingID string) bool {
	tb.Helper()

	cfg := env.Get(tb)
	if cfg.DatabaseURL == "" {
		tb.Skipf("needs direct database access (stubbed target only); running against %s", cfg.Target)
	}

	ctx := context.Background()

	conn, err := pgx.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		tb.Fatalf("connect to the stubbed database (BLACKBOX_DATABASE_URL): %v", err)
	}

	defer func() { _ = conn.Close(ctx) }()

	var n int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM bookings WHERE id = $1::uuid`, bookingID).Scan(&n); err != nil {
		tb.Fatalf("look for booking %s: %v", bookingID, err)
	}

	return n > 0
}
