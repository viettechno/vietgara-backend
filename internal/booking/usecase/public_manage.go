package usecase

import (
	"context"
	"errors"
	"time"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

// cancelWindowClosedError is domain.ErrCancelWindowClosed with the garage's
// phone, which the answer carries so the page can show it (LLD 12.5).
type cancelWindowClosedError struct{ phone string }

func (e *cancelWindowClosedError) Error() string { return domain.ErrCancelWindowClosed.Error() }
func (e *cancelWindowClosedError) Unwrap() error { return domain.ErrCancelWindowClosed }

// customerChange checks that the customer can still move or cancel the booking,
// naming the garage's phone when the window has closed.
func (p *PublicUseCase) customerChange(b *domain.Booking, g managedGarage) error {
	err := b.CheckCustomerChange(p.uc.now(), g.Settings.CancelWindow())
	if errors.Is(err, domain.ErrCancelWindowClosed) {
		return &cancelWindowClosedError{phone: g.Page.Phone}
	}

	return err
}

// Reschedule moves the booking of a manage token to another start (FR-BKG-03,
// LLD 12.4, 12.5): while it is requested or confirmed and before the
// cancellation window closes, bound by the lead time and the maximum advance like
// a new booking. It takes the contact lock, then the lock of the garage and each
// day, in the order of a creation. A confirmed booking goes back to requested
// unless the garage confirms by itself (D9); the change publishes
// booking.rescheduled only.
func (p *PublicUseCase) Reschedule(ctx context.Context, token string, startsAt time.Time) (*PublicBooking, error) {
	if startsAt.IsZero() {
		return nil, toAppError("reschedule public booking", &domain.FieldError{
			Field: fieldStartsAt, Issue: apperror.IssueRequired, Message: messageStartsAtRequired,
		})
	}

	var out PublicBooking

	err := p.forToken(ctx, token, false, func(ctx context.Context, first *domain.Booking, g managedGarage) error {
		if err := p.customerChange(first, g); err != nil {
			return err
		}

		view, err := p.reschedule(ctx, first, g, startsAt.UTC())
		out = view

		return err
	})
	if err != nil {
		return nil, toAppError("reschedule public booking", err)
	}

	return &out, nil
}

func (p *PublicUseCase) reschedule(ctx context.Context, first *domain.Booking, g managedGarage, start time.Time) (PublicBooking, error) {
	loc := zone(g.Page.Timezone)

	if err := p.lockToMove(ctx, first, loc, start); err != nil {
		return PublicBooking{}, err
	}

	// Read again under the locks: the booking may have changed meanwhile.
	b, err := p.uc.repo.FindBooking(ctx, first.GarageID, first.ID, true)
	if err != nil {
		return PublicBooking{}, err
	}

	if err := p.customerChange(b, g); err != nil {
		return PublicBooking{}, err
	}

	// Moving a booking to the start it has changes nothing: not even the lead time,
	// which only a new start is bound by, is asked.
	if start.Equal(b.StartsAt) {
		view, _, err := p.publicView(ctx, b, g.Settings)

		return view, err
	}

	res, err := p.uc.resourcesOf(ctx, b.GarageID, true)
	if err != nil {
		return PublicBooking{}, err
	}

	need, err := p.uc.needOf(ctx, g.Settings, res, b.JobIDs)
	if err != nil {
		return PublicBooking{}, err
	}

	// The customer cannot choose another technician: a busy one is cleared, and
	// the move says so (R2).
	placed, err := p.uc.claim(ctx, claimInput{
		settings: g.Settings, loc: loc, res: res, need: need, start: start, moving: b, customer: true, dropBusyTechnician: true,
	})
	if err != nil {
		return PublicBooking{}, err
	}

	stays, err := p.staysConfirmed(ctx, g.Settings, b)
	if err != nil {
		return PublicBooking{}, err
	}

	before, previous := bookingAudit(b), b.StartsAt
	changes := placed.place(b)

	if err := b.RescheduleByCustomer(placed.slot.StartsAt, placed.slot.EndsAt, p.uc.now(), stays); err != nil {
		return PublicBooking{}, err
	}

	if err := p.uc.repo.SaveBooking(ctx, b); err != nil {
		return PublicBooking{}, err
	}

	if err := p.uc.record(ctx, "", b.GarageID, ActionRescheduled, entityBooking, b.ID, before, bookingAudit(b)); err != nil {
		return PublicBooking{}, err
	}

	if err := p.uc.publishRescheduled(ctx, "", domain.ByCustomer, previous, b, changes); err != nil {
		return PublicBooking{}, err
	}

	view, _, err := p.publicView(ctx, b, g.Settings)

	return view, err
}

// lockToMove takes the locks of a customer's move: the contact's, then the garage
// and day of the booking's start and of the new start, the earlier day first
// (LLD 12.4).
func (p *PublicUseCase) lockToMove(ctx context.Context, b *domain.Booking, loc *time.Location, start time.Time) error {
	if len(b.ContactHash) > 0 {
		if err := p.uc.repo.LockContact(ctx, b.ContactHash); err != nil {
			return err
		}
	}

	from, to := domain.LocalDay(b.StartsAt, loc), domain.LocalDay(start, loc)
	if to.Before(from) {
		from, to = to, from
	}

	days := []time.Time{from}
	if !to.Equal(from) {
		days = append(days, to)
	}

	for _, day := range days {
		if err := p.uc.repo.LockDay(ctx, b.GarageID, day); err != nil {
			return err
		}
	}

	return nil
}

// staysConfirmed decides whether a confirmed booking the customer moved stays
// confirmed: the garage confirms by itself (D9), except for a deactivated
// customer, whom staff must reactivate first (D7), and for a contact with 2 or
// more no-shows when the garage requires manual confirmation after them (LLD
// 12.5): the rules of a new booking.
func (p *PublicUseCase) staysConfirmed(ctx context.Context, settings domain.Settings, b *domain.Booking) (bool, error) {
	if b.Status != domain.StatusConfirmed || !settings.AutoConfirm {
		return false, nil
	}

	// A customer staff deleted since is not checked, as before: sending the
	// booking back to requested would leave staff a booking they cannot confirm.
	switch err := p.uc.requireActiveCustomer(ctx, b); {
	case errors.Is(err, domain.ErrCustomerInactive):
		return false, nil
	case err != nil && !errors.Is(err, domain.ErrCustomerNotFound):
		return false, err
	}

	if !settings.ManualAfterNoShows {
		return true, nil
	}

	noShows, err := p.uc.repo.CountNoShows(ctx, b.GarageID, b.ContactHash)
	if err != nil {
		return false, err
	}

	return noShows < domain.ManualAfterNoShowCount, nil
}

// Cancel cancels the booking of a manage token (FR-BKG-03): while it is requested
// or confirmed and before the cancellation window closes. It publishes
// booking.cancelled with cancelled_by customer. The reason is free text and stays
// with the booking, out of the event (D30).
func (p *PublicUseCase) Cancel(ctx context.Context, token, reason string) (*PublicBooking, error) {
	reason, err := domain.CheckReason(reason, false)
	if err != nil {
		return nil, toAppError("cancel public booking", err)
	}

	var out PublicBooking

	err = p.forToken(ctx, token, true, func(ctx context.Context, b *domain.Booking, g managedGarage) error {
		if err := p.customerChange(b, g); err != nil {
			return err
		}

		before := bookingAudit(b)

		if err := b.Cancel(domain.ByCustomer, reason); err != nil {
			return err
		}

		if err := p.uc.repo.SaveBooking(ctx, b); err != nil {
			return err
		}

		if err := p.uc.record(ctx, "", b.GarageID, ActionCancelled, entityBooking, b.ID, before, bookingAudit(b)); err != nil {
			return err
		}

		if err := p.uc.publish(ctx, EventCancelled, "", "", b); err != nil {
			return err
		}

		view, _, err := p.publicView(ctx, b, g.Settings)
		out = view

		return err
	})
	if err != nil {
		return nil, toAppError("cancel public booking", err)
	}

	return &out, nil
}
