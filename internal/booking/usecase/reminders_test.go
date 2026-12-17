package usecase_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/internal/booking/usecase"
	"github.com/viettechno/vietgara-backend/internal/mocks"
)

const otherGarageID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"

type reminderEnv struct {
	*deps

	Tx     *mocks.MockBookingTransactor
	Mailer *mocks.MockBookingReminderMailer
	job    *usecase.ReminderJob
}

func newReminderJob(t *testing.T) *reminderEnv {
	t.Helper()

	uc, d := newUseCase(t)
	e := &reminderEnv{deps: d, Tx: mocks.NewMockBookingTransactor(t), Mailer: mocks.NewMockBookingReminderMailer(t)}

	e.Tx.EXPECT().InGarage(mock.Anything, mock.Anything, mock.Anything).
		RunAndReturn(func(ctx context.Context, _ string, fn func(context.Context) error) error { return fn(ctx) }).Maybe()
	e.Tx.EXPECT().Run(mock.Anything, mock.Anything).
		RunAndReturn(func(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) }).Maybe()

	e.job = usecase.NewReminderJob(usecase.ReminderDeps{UseCase: uc, Tx: e.Tx, Mailer: e.Mailer})

	return e
}

// startingIn is a confirmed booking of the garage that starts in hours and was
// confirmed (and moved, when movedAgo is not zero) that long before now.
func startingIn(id string, hours float64, confirmedAgo, movedAgo time.Duration) *domain.Booking {
	b := stored(domain.StatusConfirmed)
	b.ID = id

	start := now.Add(time.Duration(hours * float64(time.Hour)))
	b.StartsAt, b.EndsAt = start, start.Add(time.Hour)

	confirmed := now.Add(-confirmedAgo)
	b.ConfirmedAt = &confirmed

	if movedAgo > 0 {
		moved := now.Add(-movedAgo)
		b.RescheduledAt = &moved
	}

	return b
}

func TestTheReminderJobRemindsOnlyWhatIsDue(t *testing.T) {
	t.Parallel()

	const (
		due, justConfirmed, justMoved, movedEarlier = "b0000000-0000-0000-0000-000000000001", "b0000000-0000-0000-0000-000000000002",
			"b0000000-0000-0000-0000-000000000003", "b0000000-0000-0000-0000-000000000004"
	)

	e := newReminderJob(t)
	candidates := []*domain.Booking{
		startingIn(due, 20, 72*time.Hour, 0),
		// Confirmed 2 hours ago for a start in 20, 22 hours ahead: its confirmation
		// e-mail has just gone out (D13).
		startingIn(justConfirmed, 20, 2*time.Hour, 0),
		// Moved 2 hours ago to a start in 20: the e-mail of the move has just gone out (D27).
		startingIn(justMoved, 20, 72*time.Hour, 2*time.Hour),
		// Moved long enough ago: reminded for the new time.
		startingIn(movedEarlier, 20, 72*time.Hour, 30*time.Hour),
	}

	e.Repo.EXPECT().ReminderGarages(mock.Anything, is(now)).Return([]string{garageID}, nil)
	e.Repo.EXPECT().ListReminderCandidates(mock.Anything, garageID, is(now)).Return(candidates, nil)

	for _, id := range []string{due, movedEarlier} {
		e.Repo.EXPECT().TryLockJob(mock.Anything, "booking-reminder:"+id).Return(true, nil)
		e.Repo.EXPECT().FindBooking(mock.Anything, garageID, id, true).Return(candidates[map[string]int{due: 0, movedEarlier: 3}[id]], nil)
		e.Mailer.EXPECT().SendReminder(mock.Anything, garageID, id).Return(true, nil)
		e.Repo.EXPECT().MarkReminded(mock.Anything, garageID, id, is(now)).Return(true, nil)
	}

	handled, err := e.job.Run(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 2, handled)
}

func TestTheReminderJobSettlesASkippedReminderToo(t *testing.T) {
	t.Parallel()

	const id = "b0000000-0000-0000-0000-000000000001"

	e := newReminderJob(t)
	b := startingIn(id, 20, 72*time.Hour, 0)

	e.Repo.EXPECT().ReminderGarages(mock.Anything, is(now)).Return([]string{garageID}, nil)
	e.Repo.EXPECT().ListReminderCandidates(mock.Anything, garageID, is(now)).Return([]*domain.Booking{b}, nil)
	e.Repo.EXPECT().TryLockJob(mock.Anything, "booking-reminder:"+id).Return(true, nil)
	e.Repo.EXPECT().FindBooking(mock.Anything, garageID, id, true).Return(b, nil)

	// The plan has no booking, or the garage switched the type off: Notification
	// logs the skip, and the booking is settled so that it is not logged at every run.
	e.Mailer.EXPECT().SendReminder(mock.Anything, garageID, id).Return(false, nil)
	e.Repo.EXPECT().MarkReminded(mock.Anything, garageID, id, is(now)).Return(true, nil)

	handled, err := e.job.Run(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 1, handled)
}

func TestTheReminderJobSkipsWhatAnotherInstanceHolds(t *testing.T) {
	t.Parallel()

	const id = "b0000000-0000-0000-0000-000000000001"

	e := newReminderJob(t)

	e.Repo.EXPECT().ReminderGarages(mock.Anything, is(now)).Return([]string{garageID}, nil)
	e.Repo.EXPECT().ListReminderCandidates(mock.Anything, garageID, is(now)).Return([]*domain.Booking{startingIn(id, 20, 72*time.Hour, 0)}, nil)
	e.Repo.EXPECT().TryLockJob(mock.Anything, "booking-reminder:"+id).Return(false, nil)

	// No e-mail and no mark: the other instance sends it.
	handled, err := e.job.Run(t.Context())
	require.NoError(t, err)
	assert.Zero(t, handled)
}

func TestTheReminderJobReadsTheBookingAgainUnderTheLock(t *testing.T) {
	t.Parallel()

	const id = "b0000000-0000-0000-0000-000000000001"

	for name, now2 := range map[string]*domain.Booking{
		"already reminded": func() *domain.Booking {
			b := startingIn(id, 20, 72*time.Hour, 0)
			sent := now.Add(-time.Minute)
			b.ReminderSentAt = &sent

			return b
		}(),
		"cancelled meanwhile": func() *domain.Booking {
			b := startingIn(id, 20, 72*time.Hour, 0)
			b.Status = domain.StatusCancelled

			return b
		}(),
		"moved meanwhile to within 24 hours of its start": startingIn(id, 20, 72*time.Hour, time.Hour),
	} {
		e := newReminderJob(t)

		e.Repo.EXPECT().ReminderGarages(mock.Anything, is(now)).Return([]string{garageID}, nil)
		e.Repo.EXPECT().ListReminderCandidates(mock.Anything, garageID, is(now)).Return([]*domain.Booking{startingIn(id, 20, 72*time.Hour, 0)}, nil)
		e.Repo.EXPECT().TryLockJob(mock.Anything, "booking-reminder:"+id).Return(true, nil)
		e.Repo.EXPECT().FindBooking(mock.Anything, garageID, id, true).Return(now2, nil)

		handled, err := e.job.Run(t.Context())
		require.NoError(t, err, name)
		assert.Zero(t, handled, name)
	}

	// A booking that was deleted meanwhile is nothing to remind.
	e := newReminderJob(t)
	e.Repo.EXPECT().ReminderGarages(mock.Anything, is(now)).Return([]string{garageID}, nil)
	e.Repo.EXPECT().ListReminderCandidates(mock.Anything, garageID, is(now)).Return([]*domain.Booking{startingIn(id, 20, 72*time.Hour, 0)}, nil)
	e.Repo.EXPECT().TryLockJob(mock.Anything, "booking-reminder:"+id).Return(true, nil)
	e.Repo.EXPECT().FindBooking(mock.Anything, garageID, id, true).Return(nil, domain.ErrBookingNotFound)

	handled, err := e.job.Run(t.Context())
	require.NoError(t, err)
	assert.Zero(t, handled)
}

func TestAFailedReminderIsTriedAgainAndDoesNotStopTheOthers(t *testing.T) {
	t.Parallel()

	const failing, fine = "b0000000-0000-0000-0000-000000000001", "b0000000-0000-0000-0000-000000000002"

	e := newReminderJob(t)
	bad, good := startingIn(failing, 20, 72*time.Hour, 0), startingIn(fine, 21, 72*time.Hour, 0)

	e.Repo.EXPECT().ReminderGarages(mock.Anything, is(now)).Return([]string{garageID}, nil)
	e.Repo.EXPECT().ListReminderCandidates(mock.Anything, garageID, is(now)).Return([]*domain.Booking{bad, good}, nil)

	e.Repo.EXPECT().TryLockJob(mock.Anything, "booking-reminder:"+failing).Return(true, nil)
	e.Repo.EXPECT().FindBooking(mock.Anything, garageID, failing, true).Return(bad, nil)
	e.Mailer.EXPECT().SendReminder(mock.Anything, garageID, failing).Return(false, errBoom)

	e.Repo.EXPECT().TryLockJob(mock.Anything, "booking-reminder:"+fine).Return(true, nil)
	e.Repo.EXPECT().FindBooking(mock.Anything, garageID, fine, true).Return(good, nil)
	e.Mailer.EXPECT().SendReminder(mock.Anything, garageID, fine).Return(true, nil)
	e.Repo.EXPECT().MarkReminded(mock.Anything, garageID, fine, is(now)).Return(true, nil)

	// The failed one is not marked: the next run sends it.
	handled, err := e.job.Run(t.Context())
	require.ErrorIs(t, err, errBoom)
	assert.Equal(t, 1, handled)
}

func TestTheReminderJobWorksGarageByGarage(t *testing.T) {
	t.Parallel()

	e := newReminderJob(t)

	e.Repo.EXPECT().ReminderGarages(mock.Anything, is(now)).Return([]string{garageID, otherGarageID}, nil)
	e.Repo.EXPECT().ListReminderCandidates(mock.Anything, garageID, is(now)).Return(nil, errBoom)
	e.Repo.EXPECT().ListReminderCandidates(mock.Anything, otherGarageID, is(now)).Return(nil, nil)

	handled, err := e.job.Run(t.Context())
	require.ErrorIs(t, err, errBoom, "one garage's failure is returned, the others still run")
	assert.Zero(t, handled)
}

func TestTheReminderJobFailsWhenItCannotListTheGarages(t *testing.T) {
	t.Parallel()

	e := newReminderJob(t)
	e.Repo.EXPECT().ReminderGarages(mock.Anything, is(now)).Return(nil, errBoom)

	_, err := e.job.Run(t.Context())
	require.ErrorIs(t, err, errBoom)
}

func TestTheReminderJobSchedulesItselfUntilCancelled(t *testing.T) {
	t.Parallel()

	e := newReminderJob(t)
	e.Repo.EXPECT().ReminderGarages(mock.Anything, mock.Anything).Return(nil, nil)

	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Millisecond)
	defer cancel()

	done := make(chan struct{})

	go func() {
		e.job.Schedule(ctx, 10*time.Millisecond)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the job did not stop when its context was cancelled")
	}

	e.Repo.AssertCalled(t, "ReminderGarages", mock.Anything, mock.Anything)
}
