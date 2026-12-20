package usecase

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
	"github.com/viettechno/vietgara-backend/pkg/baytype"
)

// SlotView is a slot with the places taken in it.
type SlotView struct {
	domain.Slot
	// Capacity is the places the slot has: the garage's capacity per slot, or for
	// jobs that need a bay the number of bays of its type (Release 14.3).
	Capacity int
	// Taken is the places in use; for jobs that need a bay, the bays that are busy.
	Taken int
}

// Free reports whether the slot has a place left.
func (s SlotView) Free() bool { return s.Taken < s.Capacity }

// SlotsResult is the answer of ListSlots.
type SlotsResult struct {
	Slots    []SlotView
	Timezone string
}

// ListSlots returns the garage's slots in the local days [from, to), at most 14
// (FR-BKG-02): computed now from the settings, the holidays and the bookings.
// Staff are not bound by the lead time or the maximum advance (D11). With jobs,
// and while the garage has bays, a slot lasts as long as the jobs and counts the
// bays of the type they need (Release 14.3). The booking excludeBookingID, the one
// being moved, is left out of the count (empty for none), so that it is not in the
// way of its own new start.
func (uc *UseCase) ListSlots(ctx context.Context, garageID, from, to string, jobIDs []string, excludeBookingID string) (*SlotsResult, error) {
	loc, err := uc.location(ctx, garageID)
	if err != nil {
		return nil, toAppError("list booking slots", err)
	}

	first, end, err := parseRange(loc, from, to, MaxSlotRangeDays)
	if err != nil {
		return nil, err
	}

	settings, err := uc.repo.GetSettings(ctx, garageID)
	if err != nil {
		return nil, toAppError("list booking slots", err)
	}

	q, err := uc.slotsQueryFor(ctx, settings, loc, first, end, jobIDs, false)
	if err != nil {
		return nil, err
	}

	if excludeBookingID != "" {
		parsed, err := uuid.Parse(excludeBookingID)
		if err != nil {
			return nil, toAppError("list booking slots", &domain.FieldError{
				Field: "excludeBookingId", Issue: apperror.IssueInvalid, Message: "excludeBookingId is an id",
			})
		}

		q.exclude = parsed.String()
	}

	slots, err := uc.slotsWithTaken(ctx, q)
	if err != nil {
		return nil, toAppError("list booking slots", err)
	}

	return &SlotsResult{Slots: slots, Timezone: loc.String()}, nil
}

// slotsQueryFor reads the garage's bays and the need of the jobs, and returns the
// query of the slots of [first, end). jobIDs may be empty: every slot is then one
// slot long and takes no bay.
func (uc *UseCase) slotsQueryFor(
	ctx context.Context, settings domain.Settings, loc *time.Location, first, end time.Time, jobIDs []string, customer bool,
) (slotsQuery, error) {
	if len(jobIDs) > 0 {
		var err error

		if jobIDs, err = canonicalJobIDs(jobIDs); err != nil {
			return slotsQuery{}, toAppError("list booking slots", err)
		}
	}

	res, err := uc.resourcesOf(ctx, settings.GarageID, false)
	if err != nil {
		return slotsQuery{}, toAppError("list booking slots", err)
	}

	need, err := uc.needOf(ctx, settings, res, jobIDs)
	if err != nil {
		return slotsQuery{}, toAppError("list booking slots", err)
	}

	return slotsQuery{settings: settings, loc: loc, first: first, end: end, customer: customer, res: res, need: need}, nil
}

// slotsQuery says which slots to compute and count.
type slotsQuery struct {
	settings   domain.Settings
	loc        *time.Location
	first, end time.Time
	res        resources
	need       domain.Need
	exclude    string
	customer   bool
}

// slotsWithTaken computes the slots of the local days [first, end) and counts
// the places in use in each, leaving out the booking exclude (empty for none). A
// customer's slots follow the lead time and the maximum advance; staff's do not
// (D11, D37). For jobs that need a bay a place is a bay of its type, busy while
// another booking holds it; otherwise a place is one of the capacity per slot, used
// by the bookings that need no bay and hold none. A booking that needs a bay of
// the type and holds none is counted against the bays of the type.
func (uc *UseCase) slotsWithTaken(ctx context.Context, q slotsQuery) ([]SlotView, error) {
	now := uc.now()

	blocked, err := uc.repo.BlockedOverlapping(ctx, q.settings.GarageID, q.first, q.end)
	if err != nil {
		return nil, err
	}

	slots := domain.Slots(domain.SlotQuery{
		Settings: q.settings, Location: q.loc, Blocked: blocked, From: q.first, To: q.end, Now: now, Span: q.need.Span, Customer: q.customer,
	})
	if len(slots) == 0 {
		return nil, nil
	}

	held, err := uc.heldOver(ctx, q.settings, q.res, slots[0].StartsAt, slots[len(slots)-1].EndsAt, q.exclude)
	if err != nil {
		return nil, err
	}

	out := make([]SlotView, len(slots))

	for i, slot := range slots {
		out[i] = SlotView{Slot: slot, Capacity: q.settings.CapacityPerSlot}

		if q.need.BayType == baytype.None {
			out[i].Taken = domain.BaylessTaken(held, slot.StartsAt, slot.EndsAt, slotStep(q.settings))

			continue
		}

		out[i].Capacity = domain.BaysOfType(q.res.bays, q.need.BayType)
		out[i].Taken = out[i].Capacity - len(domain.FreeBays(q.res.bays, held, q.need.BayType, slot.StartsAt, slot.EndsAt, slotStep(q.settings)))
	}

	return out, nil
}

// maxNextFree is how many free starts a refusal lists.
const maxNextFree = 5

// slotFull is the 409 BOOKING_SLOT_FULL of a slot with no free place; its
// details list the next free starts after it, RFC 3339 in UTC, without
// counting the booking exclude that is being moved. The query is the one the
// start was refused under, from its day on.
func (uc *UseCase) slotFull(ctx context.Context, q slotsQuery, after time.Time) error {
	err := apperror.New(apperror.CodeFailedPrecondition, domain.ErrSlotFull.Error()).WithReason(ReasonSlotFull)

	slots, serr := uc.slotsWithTaken(ctx, q)
	if serr != nil {
		return toAppError("list next free slots", serr)
	}

	listed := 0

	for _, s := range slots {
		if listed == maxNextFree {
			break
		}

		if s.StartsAt.After(after) && s.Free() {
			err = err.WithField("nextFreeStarts", s.StartsAt.UTC().Format(time.RFC3339))
			listed++
		}
	}

	return err
}

// slotAt returns the slot of the garage that starts at start and lasts span (one
// slot when zero), so that a booking can only be made on a start of the slot
// list.
func (uc *UseCase) slotAt(
	ctx context.Context, settings domain.Settings, loc *time.Location, start time.Time, customer bool, span time.Duration,
) (domain.Slot, error) {
	day := domain.LocalDay(start, loc)

	blocked, err := uc.repo.BlockedOverlapping(ctx, settings.GarageID, day, day.AddDate(0, 0, 1))
	if err != nil {
		return domain.Slot{}, toAppError("find booking slot", err)
	}

	slots := domain.Slots(domain.SlotQuery{
		Settings: settings, Location: loc, Blocked: blocked, From: day, To: day.AddDate(0, 0, 1), Now: uc.now(), Span: span, Customer: customer,
	})

	for _, s := range slots {
		if s.StartsAt.Equal(start) {
			return s, nil
		}
	}

	return domain.Slot{}, apperror.Validation("startsAt", apperror.IssueInvalid, "startsAt is not a start of the slot list")
}
