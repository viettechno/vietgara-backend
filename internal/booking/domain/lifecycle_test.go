package domain_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
)

func TestCheckCustomerChange(t *testing.T) {
	t.Parallel()

	window := 2 * time.Hour

	// The booking starts at t0: the customer can change it until t0 - 2 h.
	for name, tc := range map[string]struct {
		status domain.Status
		now    time.Time
		want   error
	}{
		"a requested booking before the window":    {domain.StatusRequested, t0.Add(-3 * time.Hour), nil},
		"a confirmed booking before the window":    {domain.StatusConfirmed, t0.Add(-2*time.Hour - time.Second), nil},
		"a confirmed booking at the window's edge": {domain.StatusConfirmed, t0.Add(-2 * time.Hour), domain.ErrCancelWindowClosed},
		"a confirmed booking inside the window":    {domain.StatusConfirmed, t0.Add(-time.Hour), domain.ErrCancelWindowClosed},
		"a booking that started":                   {domain.StatusConfirmed, t0.Add(time.Minute), domain.ErrCancelWindowClosed},
		"an arrived booking":                       {domain.StatusArrived, t0.Add(-5 * time.Hour), domain.ErrInvalidTransition},
		"a rejected booking":                       {domain.StatusRejected, t0.Add(-5 * time.Hour), domain.ErrInvalidTransition},
		"a cancelled booking":                      {domain.StatusCancelled, t0.Add(-5 * time.Hour), domain.ErrInvalidTransition},
		"a converted booking":                      {domain.StatusConverted, t0.Add(-5 * time.Hour), domain.ErrInvalidTransition},
		"a no-show booking":                        {domain.StatusNoShow, t0.Add(-5 * time.Hour), domain.ErrInvalidTransition},
	} {
		err := booking(tc.status).CheckCustomerChange(tc.now, window)
		if tc.want == nil {
			require.NoError(t, err, name)
		} else {
			require.ErrorIs(t, err, tc.want, name)
		}
	}

	// A window of zero closes at the start.
	require.NoError(t, booking(domain.StatusConfirmed).CheckCustomerChange(t0.Add(-time.Second), 0))
	require.ErrorIs(t, booking(domain.StatusConfirmed).CheckCustomerChange(t0, 0), domain.ErrCancelWindowClosed)
}

func TestRescheduleByCustomerKeepsOrDropsTheConfirmation(t *testing.T) {
	t.Parallel()

	now := t0.Add(-72 * time.Hour)
	reminded := t0.Add(-time.Hour)

	for name, tc := range map[string]struct {
		from           domain.Status
		staysConfirmed bool
		want           domain.Status
	}{
		"a confirmed booking goes back to requested": {domain.StatusConfirmed, false, domain.StatusRequested},
		"unless the garage confirms by itself":       {domain.StatusConfirmed, true, domain.StatusConfirmed},
		"a requested booking stays requested":        {domain.StatusRequested, true, domain.StatusRequested},
	} {
		b := booking(tc.from)
		b.ReminderSentAt = &reminded

		require.NoError(t, b.RescheduleByCustomer(later, later.Add(time.Hour), now, tc.staysConfirmed), name)
		assert.Equal(t, tc.want, b.Status, name)
		assert.Equal(t, later, b.StartsAt, name)
		assert.Equal(t, &now, b.RescheduledAt, "%s: the move is recorded", name)
		assert.Nil(t, b.ReminderSentAt, "%s: the reminder is decided again for the new time", name)
	}

	arrived := booking(domain.StatusArrived)
	require.ErrorIs(t, arrived.RescheduleByCustomer(later, later.Add(time.Hour), now, true), domain.ErrInvalidTransition)
	assert.Equal(t, t0, arrived.StartsAt)
}

func TestConvert(t *testing.T) {
	t.Parallel()

	now := t0.Add(-time.Hour)

	confirmed := booking(domain.StatusConfirmed)
	require.NoError(t, confirmed.CheckConvertible())
	require.NoError(t, confirmed.Convert(domain.DocumentQuote, "doc-1", now))
	assert.Equal(t, domain.StatusConverted, confirmed.Status)
	assert.Equal(t, &now, confirmed.ArrivedAt, "converting from confirmed sets arrived_at (D8)")
	require.NotNil(t, confirmed.ConvertedToType)
	assert.Equal(t, domain.DocumentQuote, *confirmed.ConvertedToType)
	assert.Equal(t, "doc-1", *confirmed.ConvertedToID)

	arrivedAt := t0.Add(-2 * time.Hour)
	arrived := booking(domain.StatusArrived)
	arrived.ArrivedAt = &arrivedAt

	require.NoError(t, arrived.Convert(domain.DocumentRepairOrder, "doc-2", now))
	assert.Equal(t, &arrivedAt, arrived.ArrivedAt, "an arrived booking keeps the time it arrived")
	assert.Equal(t, domain.DocumentRepairOrder, *arrived.ConvertedToType)

	// A second conversion is its own refusal; every other status is not convertible.
	require.ErrorIs(t, confirmed.CheckConvertible(), domain.ErrAlreadyConverted)
	require.ErrorIs(t, confirmed.Convert(domain.DocumentQuote, "doc-3", now), domain.ErrAlreadyConverted)
	assert.Equal(t, "doc-1", *confirmed.ConvertedToID, "a refused conversion changes nothing")

	for _, s := range []domain.Status{
		domain.StatusPendingVerification, domain.StatusRequested, domain.StatusRejected, domain.StatusCancelled, domain.StatusNoShow,
	} {
		b := booking(s)
		require.ErrorIs(t, b.Convert(domain.DocumentQuote, "doc", now), domain.ErrInvalidTransition, s)
		assert.Nil(t, b.ConvertedToID, s)
	}
}

func TestReminderDue(t *testing.T) {
	t.Parallel()

	// The booking starts at t0; now is 20 hours before it, so it is in the window.
	now := t0.Add(-20 * time.Hour)

	confirmedAt := func(before time.Duration) *time.Time { c := t0.Add(-before); return &c }

	for name, tc := range map[string]struct {
		mutate func(b *domain.Booking)
		now    time.Time
		want   bool
	}{
		"confirmed two days before, 20 hours out gets the reminder": {func(b *domain.Booking) { b.ConfirmedAt = confirmedAt(48 * time.Hour) }, now, true},
		"at exactly 24 hours before the start":                      {func(b *domain.Booking) { b.ConfirmedAt = confirmedAt(48 * time.Hour) }, t0.Add(-24 * time.Hour), true},
		"confirmed exactly 24 hours before the start (D13)":         {func(b *domain.Booking) { b.ConfirmedAt = confirmedAt(24 * time.Hour) }, now, true},
		"confirmed less than 24 hours before the start (D13)":       {func(b *domain.Booking) { b.ConfirmedAt = confirmedAt(23 * time.Hour) }, now, false},
		"moved less than 24 hours before the start (D27)": {func(b *domain.Booking) {
			b.ConfirmedAt, b.RescheduledAt = confirmedAt(72*time.Hour), confirmedAt(10*time.Hour)
		}, now, false},
		"moved more than 24 hours before the start (D27)": {func(b *domain.Booking) {
			b.ConfirmedAt, b.RescheduledAt = confirmedAt(72*time.Hour), confirmedAt(30*time.Hour)
		}, now, true},
		"moved before it was confirmed again: the later of the two decides": {func(b *domain.Booking) {
			b.ConfirmedAt, b.RescheduledAt = confirmedAt(10*time.Hour), confirmedAt(40*time.Hour)
		}, now, false},
		"already reminded": {func(b *domain.Booking) {
			b.ConfirmedAt = confirmedAt(48 * time.Hour)
			sent := t0.Add(-30 * time.Hour)
			b.ReminderSentAt = &sent
		}, now, false},
		"more than 24 hours before the start": {func(b *domain.Booking) { b.ConfirmedAt = confirmedAt(72 * time.Hour) }, t0.Add(-25 * time.Hour), false},
		"at the start":                        {func(b *domain.Booking) { b.ConfirmedAt = confirmedAt(72 * time.Hour) }, t0, false},
		"after the start":                     {func(b *domain.Booking) { b.ConfirmedAt = confirmedAt(72 * time.Hour) }, t0.Add(time.Minute), false},
		"requested": {func(b *domain.Booking) {
			b.Status, b.ConfirmedAt = domain.StatusRequested, confirmedAt(48*time.Hour)
		}, now, false},
		"arrived": {func(b *domain.Booking) {
			b.Status, b.ConfirmedAt = domain.StatusArrived, confirmedAt(48*time.Hour)
		}, now, false},
		"confirmed with no time of confirmation": {func(b *domain.Booking) { b.ConfirmedAt = nil }, now, false},
	} {
		b := booking(domain.StatusConfirmed)
		tc.mutate(b)

		assert.Equal(t, tc.want, b.ReminderDue(tc.now), name)
	}
}

func TestCancelWindow(t *testing.T) {
	t.Parallel()

	s := domain.DefaultSettings("g")
	s.CancelWindowMinutes = 90

	assert.Equal(t, 90*time.Minute, s.CancelWindow())
}
