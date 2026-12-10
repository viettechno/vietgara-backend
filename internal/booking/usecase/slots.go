package usecase

import (
	"context"
	"time"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

// SlotView is a slot with the places taken in it.
type SlotView struct {
	domain.Slot
	Taken int
}

// SlotsResult is the answer of ListSlots.
type SlotsResult struct {
	Slots    []SlotView
	Capacity int
	Timezone string
}

// ListSlots returns the garage's slots in the local days [from, to), at most 14
// (FR-BKG-02): computed now from the settings, the holidays and the bookings.
// Staff are not bound by the lead time or the maximum advance (D11).
func (uc *UseCase) ListSlots(ctx context.Context, garageID, from, to string) (*SlotsResult, error) {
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

	slots, err := uc.slotsWithTaken(ctx, settings, loc, first, end, "", false)
	if err != nil {
		return nil, toAppError("list booking slots", err)
	}

	return &SlotsResult{Slots: slots, Capacity: settings.CapacityPerSlot, Timezone: loc.String()}, nil
}

// slotsWithTaken computes the slots of the local days [first, end) and counts
// the bookings that hold a place in each, leaving out the booking exclude (empty
// for none). A customer's slots follow the lead time and the maximum advance;
// staff's do not (D11, D37).
func (uc *UseCase) slotsWithTaken(
	ctx context.Context, settings domain.Settings, loc *time.Location, first, end time.Time, exclude string, customer bool,
) ([]SlotView, error) {
	now := uc.now()

	blocked, err := uc.repo.BlockedOverlapping(ctx, settings.GarageID, first, end)
	if err != nil {
		return nil, err
	}

	slots := domain.Slots(domain.SlotQuery{Settings: settings, Location: loc, Blocked: blocked, From: first, To: end, Now: now, Customer: customer})
	if len(slots) == 0 {
		return nil, nil
	}

	held, err := uc.repo.HeldIntervals(ctx, settings.GarageID, slots[0].StartsAt, slots[len(slots)-1].EndsAt, now, exclude)
	if err != nil {
		return nil, err
	}

	out := make([]SlotView, len(slots))

	for i, slot := range slots {
		out[i] = SlotView{Slot: slot}

		for _, h := range held {
			if h.StartsAt.Before(slot.EndsAt) && h.EndsAt.After(slot.StartsAt) {
				out[i].Taken++
			}
		}
	}

	return out, nil
}

// maxNextFree is how many free starts a refusal lists.
const maxNextFree = 5

// slotFull is the 409 BOOKING_SLOT_FULL of a slot with no free place; its
// details list the next free starts after it, RFC 3339 in UTC, without
// counting the booking exclude that is being moved.
func (uc *UseCase) slotFull(
	ctx context.Context, settings domain.Settings, loc *time.Location, after time.Time, exclude string, customer bool,
) error {
	err := apperror.New(apperror.CodeFailedPrecondition, domain.ErrSlotFull.Error()).WithReason(ReasonSlotFull)

	first := domain.LocalDay(after, loc)

	slots, serr := uc.slotsWithTaken(ctx, settings, loc, first, first.AddDate(0, 0, MaxSlotRangeDays), exclude, customer)
	if serr != nil {
		return toAppError("list next free slots", serr)
	}

	listed := 0

	for _, s := range slots {
		if listed == maxNextFree {
			break
		}

		if s.StartsAt.After(after) && s.Taken < settings.CapacityPerSlot {
			err = err.WithField("nextFreeStarts", s.StartsAt.UTC().Format(time.RFC3339))
			listed++
		}
	}

	return err
}

// slotAt returns the slot of the garage that starts at start, so that a booking
// can only be made on a start of the slot list.
func (uc *UseCase) slotAt(
	ctx context.Context, settings domain.Settings, loc *time.Location, start time.Time, customer bool,
) (domain.Slot, error) {
	day := domain.LocalDay(start, loc)

	blocked, err := uc.repo.BlockedOverlapping(ctx, settings.GarageID, day, day.AddDate(0, 0, 1))
	if err != nil {
		return domain.Slot{}, toAppError("find booking slot", err)
	}

	slots := domain.Slots(domain.SlotQuery{
		Settings: settings, Location: loc, Blocked: blocked, From: day, To: day.AddDate(0, 0, 1), Now: uc.now(), Customer: customer,
	})

	for _, s := range slots {
		if s.StartsAt.Equal(start) {
			return s, nil
		}
	}

	return domain.Slot{}, apperror.Validation("startsAt", apperror.IssueInvalid, "startsAt is not a start of the slot list")
}
