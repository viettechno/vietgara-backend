package usecase

import (
	"context"
	"time"

	"github.com/viettechno/vietgara-backend/internal/middleware"
	"github.com/viettechno/vietgara-backend/internal/platform/audit"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

// Maximum ranges of a request, in days (LLD 12.3, 12.7, D23).
const (
	MaxSlotRangeDays     = 14
	MaxCalendarRangeDays = 62
)

// Audited actions (Security Architecture Section 7).
const (
	ActionSettingsUpdated = "booking.settings_updated"
	ActionBlockedCreated  = "booking.blocked_period_created"
	ActionBlockedUpdated  = "booking.blocked_period_updated"
	ActionBlockedDeleted  = "booking.blocked_period_deleted"
	ActionCreated         = "booking.created"
	ActionConfirmed       = "booking.confirmed"
	ActionRejected        = "booking.rejected"
	ActionArrived         = "booking.arrived"
	ActionNoShow          = "booking.no_show"
	ActionRescheduled     = "booking.rescheduled"
	ActionCancelled       = "booking.cancelled"
	ActionConverted       = "booking.converted"
	ActionBayCreated      = "booking.bay_created"
	ActionBayUpdated      = "booking.bay_updated"

	entitySettings = "booking_settings"
	entityBlocked  = "booking_blocked_period"
	entityBooking  = "booking"
	entityBay      = "booking_bay"
)

// Deps are the dependencies of UseCase.
type Deps struct {
	Repo      Repository
	Garages   GarageReader
	Customers Customers
	Jobs      Jobs
	Audit     AuditLogger
	Events    EventPublisher
	Photos    Photos
	Owners    Owners
	// Technicians says who can be a booking's technician (Release 14.3).
	Technicians Technicians
	// Documents creates the quote or repair order of a conversion, and Visits
	// reads their progress (Release 14.2).
	Documents DocumentCreator
	Visits    VisitStatusReader
	// ManageKey signs the manage tokens (BOOKING_MANAGE_KEY, D5).
	ManageKey []byte
	// ContactKey keys the hash of a contact's e-mail, the key of the no-show
	// count (D4). The same key as the public flow's.
	ContactKey []byte
	// Now is the clock; time.Now when nil.
	Now func() time.Time
}

// UseCase is the Booking module's application service (FR-BKG-01, 02, 05).
type UseCase struct {
	repo       Repository
	garages    GarageReader
	customers  Customers
	jobs       Jobs
	audit      AuditLogger
	events     EventPublisher
	photos     Photos
	owners     Owners
	staff      Technicians
	documents  DocumentCreator
	visits     VisitStatusReader
	manageKey  []byte
	contactKey []byte
	now        clock
}

// New wires the use case.
func New(d Deps) *UseCase {
	now := d.Now
	if now == nil {
		now = time.Now
	}

	return &UseCase{
		repo: d.Repo, garages: d.Garages, customers: d.Customers, jobs: d.Jobs, audit: d.Audit, events: d.Events,
		photos: d.Photos, owners: d.Owners, staff: d.Technicians, documents: d.Documents, visits: d.Visits, manageKey: d.ManageKey,
		contactKey: d.ContactKey, now: now,
	}
}

// location returns the garage's time zone, UTC when its name is unknown.
func (uc *UseCase) location(ctx context.Context, garageID string) (*time.Location, error) {
	name, err := uc.garages.Timezone(ctx, garageID)
	if err != nil {
		return nil, err
	}

	loc, lerr := time.LoadLocation(name)
	if lerr != nil {
		return time.UTC, nil //nolint:nilerr // an unknown zone name falls back to UTC
	}

	return loc, nil
}

// record writes an audit entry in the caller's transaction.
func (uc *UseCase) record(ctx context.Context, actorID, garageID, action, entityType, entityID string, before, after any) error {
	err := uc.audit.Record(ctx, audit.Entry{
		Actor: actorID, GarageID: garageID, Action: action, EntityType: entityType, EntityID: entityID,
		Before: before, After: after, IP: middleware.ClientIP(ctx),
	})
	if err != nil {
		return toAppError("audit "+action, err)
	}

	return nil
}

// parseRange reads a [from, to) range of local dates and checks it spans from 1
// to maxDays days. It returns midnight of both days in loc.
func parseRange(loc *time.Location, from, to string, maxDays int) (time.Time, time.Time, error) {
	first, err := time.ParseInLocation(time.DateOnly, from, loc)
	if err != nil {
		return time.Time{}, time.Time{}, apperror.Validation("from", apperror.IssueInvalid, "from is a date, YYYY-MM-DD")
	}

	end, err := time.ParseInLocation(time.DateOnly, to, loc)
	if err != nil {
		return time.Time{}, time.Time{}, apperror.Validation("to", apperror.IssueInvalid, "to is a date, YYYY-MM-DD")
	}

	if !end.After(first) {
		return time.Time{}, time.Time{}, apperror.Validation("to", apperror.IssueInvalid, "to must be after from")
	}

	if end.After(first.AddDate(0, 0, maxDays)) {
		return time.Time{}, time.Time{}, apperror.Validation("to", apperror.IssueInvalid, "the range is longer than the allowed days")
	}

	return first, end, nil
}
