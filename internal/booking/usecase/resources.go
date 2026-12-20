package usecase

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
	"github.com/viettechno/vietgara-backend/pkg/baytype"
)

// errNoFreeBay is the refusal of a start where every bay of the type the jobs
// need is busy; it reaches the caller as BOOKING_SLOT_FULL.
var errNoFreeBay = errors.New("no bay of the needed type is free")

// resources are the garage's active bays, read once for a request (Release 14.3,
// LLD 12.11). A garage with no active bay keeps one-slot bookings and no bay at
// all (R3).
type resources struct {
	bays []domain.Bay
}

func (r resources) on() bool { return len(r.bays) > 0 }

// bay returns the active bay with the id, or nil.
func (r resources) bay(id string) *domain.Bay {
	for i := range r.bays {
		if r.bays[i].ID == id {
			return &r.bays[i]
		}
	}

	return nil
}

// resourcesOf reads the garage's active bays; share locks them against being
// deactivated while a booking is placed (LLD 12.4).
func (uc *UseCase) resourcesOf(ctx context.Context, garageID string, share bool) (resources, error) {
	bays, err := uc.repo.ActiveBays(ctx, garageID, share)
	if err != nil {
		return resources{}, err
	}

	return resources{bays: bays}, nil
}

// needOf is what a booking for the jobs asks of the garage (R3, R4). Without
// resources, or without a job, the jobs are not read. A job whose bay type the
// garage has no active bay of needs no bay, so its slots never disappear.
func (uc *UseCase) needOf(ctx context.Context, settings domain.Settings, res resources, jobIDs []string) (domain.Need, error) {
	if !res.on() || len(jobIDs) == 0 {
		return domain.NeedOf(settings.SlotMinutes, false, nil), nil
	}

	needs, err := uc.jobs.Needs(ctx, settings.GarageID, jobIDs)
	if err != nil {
		return domain.Need{}, err
	}

	return needOfJobs(settings, res, inOrder(jobIDs, needs)), nil
}

// inOrder puts the needs in the order of the ids, leaving out an id that has none.
func inOrder(ids []string, needs []JobNeedView) []JobNeedView {
	byID := make(map[string]JobNeedView, len(needs))
	for _, n := range needs {
		byID[n.ID] = n
	}

	out := make([]JobNeedView, 0, len(ids))

	for _, id := range ids {
		if n, ok := byID[id]; ok {
			out = append(out, n)
		}
	}

	return out
}

func needOfJobs(settings domain.Settings, res resources, jobs []JobNeedView) domain.Need {
	needs := make([]domain.JobNeed, len(jobs))

	for i, j := range jobs {
		needs[i] = domain.JobNeed{DurationMinutes: j.DurationMinutes, BayType: j.BayType}
		if domain.BaysOfType(res.bays, j.BayType) == 0 {
			needs[i].BayType = baytype.None
		}
	}

	return domain.NeedOf(settings.SlotMinutes, true, needs)
}

// heldOver returns the bookings that hold a place over [from, to), each of those
// that hold no bay with the type of bay its jobs need now. They are the bookings
// made before the garage had a bay of the type or before the job needed one: they
// take a bay of the type when they are placed again, so they count against the
// bays of the type, not against the capacity of the slots (Release 14.3).
func (uc *UseCase) heldOver(
	ctx context.Context, settings domain.Settings, res resources, from, to time.Time, excludeID string,
) ([]domain.Held, error) {
	held, err := uc.repo.HeldIntervals(ctx, settings.GarageID, from, to, uc.now(), excludeID)
	if err != nil {
		return nil, err
	}

	if !res.on() {
		return held, nil
	}

	var ids []string

	for _, h := range held {
		if h.BayID == "" {
			ids = append(ids, h.JobIDs...)
		}
	}

	if len(ids) == 0 {
		return held, nil
	}

	needs, err := uc.jobs.Needs(ctx, settings.GarageID, slices.Compact(slices.Sorted(slices.Values(ids))))
	if err != nil {
		return nil, err
	}

	for i, h := range held {
		if h.BayID == "" {
			held[i].NeedsBay = needOfJobs(settings, res, inOrder(h.JobIDs, needs)).BayType
		}
	}

	return held, nil
}

// slotStep is the length of one slot of the garage.
func slotStep(settings domain.Settings) time.Duration {
	return time.Duration(settings.SlotMinutes) * time.Minute
}

// claimInput is what claim places: a new booking, or the booking moving.
type claimInput struct {
	settings domain.Settings
	loc      *time.Location
	res      resources
	need     domain.Need
	start    time.Time
	// moving is the booking being moved, rescheduled, confirmed or verified; nil
	// for a new booking. Its own bay and technician are not in conflict with it.
	moving *domain.Booking
	// overbook allows more bookings than the capacity of the bay-less slots; it
	// never allows a bay or a technician to be held twice (D10).
	overbook bool
	customer bool
	// bayID and technicianID are what the request names: nil keeps the moving
	// booking's own (a new booking has none), "" clears it, an id sets it.
	bayID, technicianID *string
	// dropBusyTechnician clears the technician of a booking a customer moves when
	// they are busy at the new time, instead of refusing (the customer cannot
	// choose another).
	dropBusyTechnician bool
}

func (in claimInput) excludeID() string {
	if in.moving == nil {
		return ""
	}

	return in.moving.ID
}

// sameSlot reports whether the request leaves the booking where it is in time.
func (in claimInput) sameSlot() bool {
	return in.moving != nil && in.start.Equal(in.moving.StartsAt)
}

// claimed is where a booking is placed: its interval, its bay and technician.
type claimed struct {
	slot         domain.Slot
	bayID        *string
	technicianID *string
}

// claim checks that the interval is free for the booking and chooses its bay and
// technician (LLD 12.4, 12.11). The caller holds the lock of the garage and the
// local day. It checks that the start is a start of the slot list (a customer's,
// when customer), that a bay of the needed type is free for the whole interval,
// or else that the bay-less capacity has a place (unless overbook), and that the
// technician is free; a refusal is an API error.
func (uc *UseCase) claim(ctx context.Context, in claimInput) (claimed, error) {
	var (
		slot domain.Slot
		err  error
	)

	if in.sameSlot() {
		// The booking stays where it is: the start was valid when it was made, and
		// may have started since. Its interval is the one stored (D53).
		slot = domain.Slot{StartsAt: in.moving.StartsAt, EndsAt: in.moving.EndsAt}
	} else if slot, err = uc.slotAt(ctx, in.settings, in.loc, in.start, in.customer, in.need.Span); err != nil {
		return claimed{}, err
	}

	held, err := uc.heldOver(ctx, in.settings, in.res, slot.StartsAt, slot.EndsAt, in.excludeID())
	if err != nil {
		return claimed{}, toAppError("count bookings", err)
	}

	out := claimed{slot: slot}

	bay, err := pickBay(in, slot, held)
	if errors.Is(err, errNoFreeBay) {
		return claimed{}, uc.slotFull(ctx, in.query(slot.StartsAt), slot.StartsAt)
	}

	if err != nil {
		return claimed{}, toAppError("choose bay", err)
	}

	if bay != nil {
		out.bayID = &bay.ID
	} else if in.checksCapacity() && !in.overbook &&
		domain.BaylessTaken(held, slot.StartsAt, slot.EndsAt, slotStep(in.settings)) >= in.settings.CapacityPerSlot {
		return claimed{}, uc.slotFull(ctx, in.query(slot.StartsAt), slot.StartsAt)
	}

	if out.technicianID, err = uc.pickTechnician(ctx, in, slot, held); err != nil {
		return claimed{}, toAppError("choose technician", err)
	}

	return out, nil
}

// keepsBay says whether a booking that is not moved in time keeps its bay when
// the request names none: any booking placed and verified. An unverified booking
// is checked again, and takes another free bay when its own is gone.
func (in claimInput) keepsBay() bool {
	return in.sameSlot() && in.moving.Status != domain.StatusPendingVerification
}

// checksCapacity says whether a booking with no bay has to find a place under the
// capacity: a new one, one that moves in time, one that is verified, and one that
// gives up its bay. A booking that stays in its slot with no bay was counted when
// it was made, and may have been overbooked then.
func (in claimInput) checksCapacity() bool {
	switch {
	case in.moving == nil, !in.sameSlot():
		return true
	case in.moving.Status == domain.StatusPendingVerification:
		return true
	default:
		return in.moving.BayID != nil
	}
}

// query is the slot query that lists the starts like the one claimed, for the
// next free starts a refusal names.
func (in claimInput) query(after time.Time) slotsQuery {
	first := domain.LocalDay(after, in.loc)

	return slotsQuery{
		settings: in.settings, loc: in.loc, res: in.res, need: in.need, exclude: in.excludeID(), customer: in.customer,
		first: first, end: first.AddDate(0, 0, MaxSlotRangeDays),
	}
}

// pickBay chooses the booking's bay over the slot: the bay the request names, else
// the booking's own when it stays in its slot (or none), else its own when it is
// still free, else the first free bay of the type the jobs need (R7), else none
// for a booking that needs no bay. A named bay that is busy is a
// *domain.ConflictError.
func pickBay(in claimInput, slot domain.Slot, held []domain.Held) (*domain.Bay, error) {
	if in.bayID != nil && *in.bayID != "" {
		return namedBay(in, slot, held)
	}

	if kept, ok := keptBay(in, slot, held); ok {
		return kept, nil
	}

	if in.need.BayType == baytype.None {
		return nil, nil
	}

	free := domain.FreeBays(in.res.bays, held, in.need.BayType, slot.StartsAt, slot.EndsAt, slotStep(in.settings))
	if len(free) == 0 {
		return nil, errNoFreeBay
	}

	return &free[0], nil
}

// keptBay is the bay a booking keeps when the request names none (ok is false when
// it takes another). A request that names no bay, for a booking that stays in its
// slot, keeps the bay it has, or none. Otherwise, and for a request that names ""
// when the jobs need a bay (any free bay), it keeps its own bay while that is
// active, of the type the jobs need and free, so that a booking is never moved
// from a bay it can keep. A booking whose jobs need no bay lets its bay go when it
// moves in time.
func keptBay(in claimInput, slot domain.Slot, held []domain.Held) (*domain.Bay, bool) {
	if in.moving == nil {
		return nil, false
	}

	anyBay := in.bayID != nil && in.need.BayType != baytype.None // "": any free bay, the own one first
	if in.bayID != nil && !anyBay {
		return nil, false
	}

	if in.bayID == nil && in.keepsBay() {
		// A technician-only change, or a job whose bay type was edited since, does
		// not plan the booking again.
		if in.moving.BayID == nil {
			return nil, true
		}

		return &domain.Bay{ID: *in.moving.BayID}, true
	}

	if in.moving.BayID == nil {
		return nil, false
	}

	if in.need.BayType == baytype.None {
		// The jobs need no bay now (the job's type was cleared, or the garage has no
		// bay of it): a booking that moves in time lets go of the bay it holds, and
		// counts against the capacity of the slots instead.
		return nil, false
	}

	bay := in.res.bay(*in.moving.BayID)
	if bay == nil || bay.Type != in.need.BayType {
		return nil, false
	}

	if _, busy := domain.BayClash(held, bay.ID, slot.StartsAt, slot.EndsAt); busy {
		return nil, false
	}

	return bay, true
}

// namedBay checks the bay the request names: an active bay of the garage, of the
// type the jobs need, and free over the slot.
func namedBay(in claimInput, slot domain.Slot, held []domain.Held) (*domain.Bay, error) {
	id, err := canonicalID("bayId", *in.bayID)
	if err != nil {
		return nil, err
	}

	bay := in.res.bay(id)
	if bay == nil {
		return nil, &domain.FieldError{Field: "bayId", Issue: apperror.IssueInvalid, Message: "bayId is not an active bay of the garage"}
	}

	if in.need.BayType != baytype.None && bay.Type != in.need.BayType {
		return nil, &domain.FieldError{
			Field: "bayId", Issue: apperror.IssueInvalid, Message: "the jobs need a bay of type " + string(in.need.BayType),
		}
	}

	if clash, busy := domain.BayClash(held, bay.ID, slot.StartsAt, slot.EndsAt); busy {
		return nil, &domain.ConflictError{Err: domain.ErrBayConflict, BookingID: clash.ID}
	}

	return bay, nil
}

// pickTechnician chooses the booking's technician over the slot: the one the
// request names, who must be an active member of the staff (unless it is the one
// the booking has) and free, else the
// booking's own when it is free. A busy technician is a *domain.ConflictError,
// unless a customer moves the booking, which clears them.
func (uc *UseCase) pickTechnician(ctx context.Context, in claimInput, slot domain.Slot, held []domain.Held) (*string, error) {
	if in.technicianID != nil && *in.technicianID != "" {
		return uc.namedTechnician(ctx, in, slot, held)
	}

	if in.technicianID != nil || in.moving == nil || in.moving.TechnicianID == nil {
		return nil, nil
	}

	id, err := freeTechnician(*in.moving.TechnicianID, slot, held)
	if in.dropBusyTechnician && errors.Is(err, domain.ErrTechnicianConflict) {
		return nil, nil
	}

	return id, err
}

// namedTechnician checks the technician the request names: an active member of the
// staff, unless it is the one the booking has, and free over the slot. The booking's
// own technician may have left the staff since: keeping them is not a choice, so
// only the clash in time is checked.
func (uc *UseCase) namedTechnician(ctx context.Context, in claimInput, slot domain.Slot, held []domain.Held) (*string, error) {
	id, err := canonicalID("technicianId", *in.technicianID)
	if err != nil {
		return nil, err
	}

	if in.moving == nil || in.moving.TechnicianID == nil || *in.moving.TechnicianID != id {
		active, err := uc.staff.Active(ctx, in.settings.GarageID, id)
		if err != nil {
			return nil, err
		}

		if !active {
			return nil, domain.ErrTechnicianNotStaff
		}
	}

	return freeTechnician(id, slot, held)
}

func freeTechnician(id string, slot domain.Slot, held []domain.Held) (*string, error) {
	if clash, busy := domain.TechnicianClash(held, id, slot.StartsAt, slot.EndsAt); busy {
		return nil, &domain.ConflictError{Err: domain.ErrTechnicianConflict, BookingID: clash.ID}
	}

	return &id, nil
}

// canonicalID reads an id of a request in its canonical form.
func canonicalID(field, id string) (string, error) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return "", &domain.FieldError{Field: field, Issue: apperror.IssueInvalid, Message: field + " is an id"}
	}

	return parsed.String(), nil
}

// resourceChanges says what a placement changed of a booking's bay and technician.
type resourceChanges struct {
	bay, technician bool
}

func (c resourceChanges) any() bool { return c.bay || c.technician }

// place sets the booking's bay and technician from the placement, and says what
// changed.
func (c claimed) place(b *domain.Booking) resourceChanges {
	changes := resourceChanges{bay: !sameID(b.BayID, c.bayID), technician: !sameID(b.TechnicianID, c.technicianID)}
	b.BayID, b.TechnicianID = c.bayID, c.technicianID

	return changes
}

func sameID(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}

	return *a == *b
}
