package domain_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
)

var (
	t0    = time.Date(2026, 12, 3, 3, 0, 0, 0, time.UTC)
	later = t0.Add(48 * time.Hour)
)

func booking(status domain.Status) *domain.Booking {
	b := domain.NewStaffBooking("b-1", "g-1", t0, t0.Add(time.Hour), t0.Add(-24*time.Hour))
	b.Status = status

	return b
}

func TestStatusValidity(t *testing.T) {
	t.Parallel()

	for _, s := range []domain.Status{
		domain.StatusPendingVerification, domain.StatusRequested, domain.StatusConfirmed, domain.StatusRejected,
		domain.StatusArrived, domain.StatusConverted, domain.StatusCancelled, domain.StatusNoShow,
	} {
		assert.True(t, s.IsValid(), s)
	}

	assert.False(t, domain.Status("expired").IsValid())
	assert.False(t, domain.Status("").IsValid())
}

func TestNewStaffBooking(t *testing.T) {
	t.Parallel()

	b := domain.NewStaffBooking("b-1", "g-1", t0, t0.Add(time.Hour), t0)
	assert.Equal(t, domain.StatusConfirmed, b.Status)
	assert.Equal(t, domain.SourceStaff, b.Source)
	assert.Equal(t, "vi", b.Locale)
	require.NotNil(t, b.ConfirmedAt)
	assert.Equal(t, t0, *b.ConfirmedAt)
}

func TestReminderChannel(t *testing.T) {
	t.Parallel()

	b := booking(domain.StatusConfirmed)
	assert.Equal(t, domain.ReminderChannelNone, b.ReminderChannel())

	empty := ""
	b.ContactEmail = &empty
	assert.Equal(t, domain.ReminderChannelNone, b.ReminderChannel())

	addr := "an@example.test"
	b.ContactEmail = &addr
	assert.Equal(t, domain.ReminderChannelEmail, b.ReminderChannel())
}

func TestConfirmAndReject(t *testing.T) {
	t.Parallel()

	b := booking(domain.StatusRequested)
	require.NoError(t, b.Confirm(later))
	assert.Equal(t, domain.StatusConfirmed, b.Status)
	assert.Equal(t, later, *b.ConfirmedAt)

	require.ErrorIs(t, b.Confirm(later), domain.ErrInvalidTransition, "confirming twice")
	require.ErrorIs(t, b.Reject("no"), domain.ErrInvalidTransition, "a confirmed booking is not rejected")

	b = booking(domain.StatusRequested)
	require.NoError(t, b.Reject("No technician that day"))
	assert.Equal(t, domain.StatusRejected, b.Status)
	assert.Equal(t, "No technician that day", *b.StatusReason)
	require.ErrorIs(t, b.Confirm(later), domain.ErrInvalidTransition)
}

func TestMarkArrived(t *testing.T) {
	t.Parallel()

	b := booking(domain.StatusConfirmed)
	require.NoError(t, b.MarkArrived(later))
	assert.Equal(t, domain.StatusArrived, b.Status)
	assert.Equal(t, later, *b.ArrivedAt)

	for _, s := range []domain.Status{domain.StatusRequested, domain.StatusRejected, domain.StatusArrived, domain.StatusCancelled, domain.StatusNoShow} {
		require.ErrorIs(t, booking(s).MarkArrived(later), domain.ErrInvalidTransition, s)
	}
}

func TestMarkNoShow(t *testing.T) {
	t.Parallel()

	b := booking(domain.StatusConfirmed)
	err := b.MarkNoShow(t0.Add(-time.Minute))
	require.ErrorIs(t, err, domain.ErrInvalidTransition, "not before the start")
	assert.Contains(t, err.Error(), "not started")
	assert.Equal(t, domain.StatusConfirmed, b.Status)

	require.NoError(t, b.MarkNoShow(t0))
	assert.Equal(t, domain.StatusNoShow, b.Status)

	for _, s := range []domain.Status{domain.StatusRequested, domain.StatusArrived, domain.StatusConverted} {
		require.ErrorIs(t, booking(s).MarkNoShow(later), domain.ErrInvalidTransition, s)
	}
}

func TestCancel(t *testing.T) {
	t.Parallel()

	for _, s := range []domain.Status{domain.StatusRequested, domain.StatusConfirmed} {
		b := booking(s)
		require.NoError(t, b.Cancel(domain.ByStaff, "The customer called"))
		assert.Equal(t, domain.StatusCancelled, b.Status)
		assert.Equal(t, domain.ByStaff, *b.CancelledBy)
		assert.Equal(t, "The customer called", *b.StatusReason)
	}

	b := booking(domain.StatusConfirmed)
	require.NoError(t, b.Cancel(domain.ByStaff, ""))
	assert.Nil(t, b.StatusReason, "no reason, none kept")

	for _, s := range []domain.Status{domain.StatusArrived, domain.StatusConverted, domain.StatusRejected, domain.StatusCancelled, domain.StatusNoShow} {
		require.ErrorIs(t, booking(s).Cancel(domain.ByStaff, ""), domain.ErrInvalidTransition, s)
	}
}

func TestReschedule(t *testing.T) {
	t.Parallel()

	b := booking(domain.StatusConfirmed)
	sent := t0.Add(-time.Hour)
	b.ReminderSentAt = &sent

	require.NoError(t, b.Reschedule(later, later.Add(time.Hour), t0))
	assert.Equal(t, domain.StatusConfirmed, b.Status, "the status is kept")
	assert.Equal(t, later, b.StartsAt)
	assert.Equal(t, later.Add(time.Hour), b.EndsAt)
	assert.Equal(t, t0, *b.RescheduledAt)
	assert.Nil(t, b.ReminderSentAt, "the reminder is decided again for the new time")

	b = booking(domain.StatusRequested)
	require.NoError(t, b.Reschedule(later, later.Add(time.Hour), t0))
	assert.Equal(t, domain.StatusRequested, b.Status)

	for _, s := range []domain.Status{domain.StatusArrived, domain.StatusConverted, domain.StatusRejected, domain.StatusCancelled, domain.StatusNoShow} {
		b := booking(s)
		require.ErrorIs(t, b.CheckReschedulable(), domain.ErrInvalidTransition, s)
		require.ErrorIs(t, b.Reschedule(later, later.Add(time.Hour), t0), domain.ErrInvalidTransition, s)
		assert.Equal(t, t0, b.StartsAt, "a refused move changes nothing")
	}
}

func TestCheckInputs(t *testing.T) {
	t.Parallel()

	ids, err := domain.CheckJobIDs([]string{"a", "b", "a"})
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b"}, ids, "a job once, in order")

	_, err = domain.CheckJobIDs(nil)
	assert.Equal(t, "jobIds", fieldOf(t, err).Field)

	many := make([]string, 11)
	for i := range many {
		many[i] = string(rune('a' + i))
	}

	_, err = domain.CheckJobIDs(many)
	assert.Equal(t, "jobIds", fieldOf(t, err).Field)

	desc, err := domain.CheckDescription("  Brake noise  ")
	require.NoError(t, err)
	assert.Equal(t, "Brake noise", desc)

	_, err = domain.CheckDescription(strings.Repeat("x", 1001))
	assert.Equal(t, "too_long", fieldOf(t, err).Issue)

	reason, err := domain.CheckReason("  because ", true)
	require.NoError(t, err)
	assert.Equal(t, "because", reason)

	_, err = domain.CheckReason("  ", true)
	assert.Equal(t, "required", fieldOf(t, err).Issue)

	reason, err = domain.CheckReason("", false)
	require.NoError(t, err)
	assert.Empty(t, reason)

	_, err = domain.CheckReason(strings.Repeat("x", 501), false)
	assert.Equal(t, "too_long", fieldOf(t, err).Issue)

	assert.Contains(t, (&domain.FieldError{Field: "reason", Message: "bad"}).Error(), "reason")
}
