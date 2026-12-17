package usecase

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
)

// DefaultReminderInterval is how often the reminder job runs (FR-BKG-06, D27).
const DefaultReminderInterval = 15 * time.Minute

// ReminderDeps are the dependencies of ReminderJob.
type ReminderDeps struct {
	// UseCase is the staff side, which holds the repository and the clock.
	UseCase *UseCase
	Tx      Transactor
	Mailer  ReminderMailer
}

// ReminderJob e-mails the customers of confirmed bookings 24 hours before the
// slot (Release 14.2, FR-BKG-06, LLD 12.8, D13, D27).
type ReminderJob struct {
	uc     *UseCase
	tx     Transactor
	mailer ReminderMailer
}

// NewReminderJob wires the reminder job.
func NewReminderJob(d ReminderDeps) *ReminderJob {
	return &ReminderJob{uc: d.UseCase, tx: d.Tx, mailer: d.Mailer}
}

// Schedule runs the job now and then every interval until ctx is cancelled.
func (j *ReminderJob) Schedule(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		if _, err := j.Run(ctx); err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "booking: reminder job failed", "error", err)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Run sends the reminders that are due and returns how many bookings it handled
// (sent or skipped and logged). Each booking is handled in a transaction of its
// own that first takes an advisory lock on it, so a second instance running the
// job at the same time skips what the first is sending; the booking's
// reminder_sent_at is set in the same transaction as the log row of the e-mail.
// A failure on one booking does not stop the others; all failures are returned
// together and the booking is tried again at the next run.
func (j *ReminderJob) Run(ctx context.Context) (int, error) {
	now := j.uc.now()

	var garages []string

	err := j.tx.Run(ctx, func(ctx context.Context) error {
		var err error

		garages, err = j.uc.repo.ReminderGarages(ctx, now)

		return err
	})
	if err != nil {
		return 0, toAppError("list reminder garages", err)
	}

	var (
		handled int
		errs    []error
	)

	for _, garageID := range garages {
		n, err := j.remindGarage(ctx, garageID, now)
		handled += n

		if err != nil {
			errs = append(errs, err)
		}
	}

	return handled, errors.Join(errs...)
}

func (j *ReminderJob) remindGarage(ctx context.Context, garageID string, now time.Time) (int, error) {
	var due []*domain.Booking

	err := j.tx.InGarage(ctx, garageID, func(ctx context.Context) error {
		candidates, err := j.uc.repo.ListReminderCandidates(ctx, garageID, now)
		if err != nil {
			return err
		}

		for _, b := range candidates {
			if b.ReminderDue(now) {
				due = append(due, b)
			}
		}

		return nil
	})
	if err != nil {
		return 0, err
	}

	var (
		handled int
		errs    []error
	)

	for _, b := range due {
		done, err := j.remind(ctx, garageID, b.ID, now)
		if err != nil {
			errs = append(errs, err)

			continue
		}

		if done {
			handled++
		}
	}

	return handled, errors.Join(errs...)
}

// remind sends one reminder in the booking's own transaction; the booking is
// read again once the lock is held.
func (j *ReminderJob) remind(ctx context.Context, garageID, bookingID string, now time.Time) (bool, error) {
	var done bool

	err := j.tx.InGarage(ctx, garageID, func(ctx context.Context) error {
		locked, err := j.uc.repo.TryLockJob(ctx, "booking-reminder:"+bookingID)
		if err != nil || !locked {
			return err
		}

		b, err := j.uc.repo.FindBooking(ctx, garageID, bookingID, true)
		if errors.Is(err, domain.ErrBookingNotFound) {
			return nil
		}

		if err != nil {
			return err
		}

		if !b.ReminderDue(now) {
			return nil
		}

		// A garage whose plan leaves booking out, a type it switched off, a contact
		// with no address or a suppressed one: the skip is logged and the booking is
		// settled, so it is not logged again at every run.
		if _, err := j.mailer.SendReminder(ctx, garageID, bookingID); err != nil {
			return err
		}

		done, err = j.uc.repo.MarkReminded(ctx, garageID, bookingID, j.uc.now())

		return err
	})

	return done, err
}
