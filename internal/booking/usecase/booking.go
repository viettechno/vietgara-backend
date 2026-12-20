package usecase

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
	"github.com/viettechno/vietgara-backend/pkg/email"
	"github.com/viettechno/vietgara-backend/pkg/phone"
)

// BookingView is a booking with what is computed when it is read.
type BookingView struct {
	*domain.Booking
	// OutsideWorkingHours is set when the booking no longer fits the garage's
	// working hours as they are now (LLD 12.3).
	OutsideWorkingHours bool
	// CustomerDeactivated is set while the booking's customer is deactivated:
	// staff reactivate it before confirming (LLD 12.6, D7).
	CustomerDeactivated bool
	// PhotoFileIDs are the photos the customer added; read for one booking only.
	PhotoFileIDs []string
	// Visit is the progress of the document a converted booking became (FR-BKG-11).
	Visit *Visit
}

// ListResult is the answer of List.
type ListResult struct {
	Bookings []BookingView
	Timezone string
}

// List returns the bookings starting in the local days [from, to), at most 62
// (FR-BKG-05), earliest first; status filters to one status.
func (uc *UseCase) List(ctx context.Context, garageID, from, to string, status domain.Status) (*ListResult, error) {
	if status != "" && !status.IsValid() {
		return nil, apperror.Validation("status", apperror.IssueInvalid, "status is not a booking status")
	}

	loc, err := uc.location(ctx, garageID)
	if err != nil {
		return nil, toAppError("list bookings", err)
	}

	first, end, err := parseRange(loc, from, to, MaxCalendarRangeDays)
	if err != nil {
		return nil, err
	}

	settings, err := uc.repo.GetSettings(ctx, garageID)
	if err != nil {
		return nil, toAppError("list bookings", err)
	}

	bookings, err := uc.repo.ListBookings(ctx, garageID, first, end, status)
	if err != nil {
		return nil, toAppError("list bookings", err)
	}

	inactive, err := uc.inactiveCustomers(ctx, garageID, bookings)
	if err != nil {
		return nil, toAppError("list bookings", err)
	}

	visits, err := uc.visitsOf(ctx, garageID, bookings)
	if err != nil {
		return nil, toAppError("list bookings", err)
	}

	out := make([]BookingView, len(bookings))

	for i, b := range bookings {
		out[i] = view(b, settings, loc)
		out[i].CustomerDeactivated = b.CustomerID != nil && inactive[*b.CustomerID]
		out[i].Visit = visitOf(b, visits)
	}

	return &ListResult{Bookings: out, Timezone: loc.String()}, nil
}

// Get returns one booking, with the photos its customer added.
func (uc *UseCase) Get(ctx context.Context, garageID, bookingID string) (BookingView, error) {
	b, err := uc.find(ctx, garageID, bookingID, false)
	if err != nil {
		return BookingView{}, err
	}

	v, err := uc.viewOf(ctx, garageID, b)
	if err != nil {
		return BookingView{}, err
	}

	if v.PhotoFileIDs, err = uc.photos.IDs(ctx, garageID, b.ID); err != nil {
		return BookingView{}, toAppError("read booking photos", err)
	}

	return v, nil
}

func (uc *UseCase) viewOf(ctx context.Context, garageID string, b *domain.Booking) (BookingView, error) {
	loc, err := uc.location(ctx, garageID)
	if err != nil {
		return BookingView{}, toAppError("read booking", err)
	}

	settings, err := uc.repo.GetSettings(ctx, garageID)
	if err != nil {
		return BookingView{}, toAppError("read booking", err)
	}

	inactive, err := uc.inactiveCustomers(ctx, garageID, []*domain.Booking{b})
	if err != nil {
		return BookingView{}, toAppError("read booking", err)
	}

	visits, err := uc.visitsOf(ctx, garageID, []*domain.Booking{b})
	if err != nil {
		return BookingView{}, toAppError("read booking", err)
	}

	v := view(b, settings, loc)
	v.CustomerDeactivated = b.CustomerID != nil && inactive[*b.CustomerID]
	v.Visit = visitOf(b, visits)

	return v, nil
}

// visitsOf reads, in one batch, the progress of the documents the converted
// bookings became (FR-BKG-11).
func (uc *UseCase) visitsOf(ctx context.Context, garageID string, bookings []*domain.Booking) (map[DocumentRef]Visit, error) {
	var refs []DocumentRef

	for _, b := range bookings {
		if ref, ok := documentOf(b); ok {
			refs = append(refs, ref)
		}
	}

	if len(refs) == 0 {
		return nil, nil
	}

	return uc.visits.Visits(ctx, garageID, refs)
}

func documentOf(b *domain.Booking) (DocumentRef, bool) {
	if b.ConvertedToType == nil || b.ConvertedToID == nil {
		return DocumentRef{}, false
	}

	return DocumentRef{Type: *b.ConvertedToType, ID: *b.ConvertedToID}, true
}

// visitOf is the visit of a converted booking, nil when it has none or its
// document is gone.
func visitOf(b *domain.Booking, visits map[DocumentRef]Visit) *Visit {
	ref, ok := documentOf(b)
	if !ok {
		return nil
	}

	v, ok := visits[ref]
	if !ok {
		return nil
	}

	return &v
}

// inactiveCustomers marks which customers of the bookings are deactivated.
func (uc *UseCase) inactiveCustomers(ctx context.Context, garageID string, bookings []*domain.Booking) (map[string]bool, error) {
	var ids []string

	for _, b := range bookings {
		if b.CustomerID != nil {
			ids = append(ids, *b.CustomerID)
		}
	}

	if len(ids) == 0 {
		return nil, nil
	}

	return uc.customers.InactiveIDs(ctx, garageID, ids)
}

// view adds what is computed on read. The warning of a booking outside the
// working hours only helps while staff can still act on it: a requested or
// confirmed booking.
func view(b *domain.Booking, settings domain.Settings, loc *time.Location) BookingView {
	open := b.Status == domain.StatusRequested || b.Status == domain.StatusConfirmed

	return BookingView{Booking: b, OutsideWorkingHours: open && !domain.FitsWorkingHours(settings.WorkingHours, loc, b.StartsAt, b.EndsAt)}
}

func (uc *UseCase) find(ctx context.Context, garageID, bookingID string, forUpdate bool) (*domain.Booking, error) {
	if _, err := uuid.Parse(bookingID); err != nil {
		return nil, toAppError("find booking", domain.ErrBookingNotFound)
	}

	b, err := uc.repo.FindBooking(ctx, garageID, bookingID, forUpdate)
	if err != nil {
		return nil, toAppError("find booking", err)
	}

	return b, nil
}

// CreateRequest is the input of Create: a customer (and vehicle), or a
// contact, the jobs and a start.
type CreateRequest struct {
	GarageID     string
	ActorID      string
	CustomerID   string
	VehicleID    string
	Contact      Contact
	VehiclePlate string
	JobIDs       []string
	StartsAt     time.Time
	Description  string
	Overbook     bool
	// BayID and TechnicianID are optional (Release 14.3): without a bay, the first
	// free bay of the type the jobs need is taken (R7).
	BayID, TechnicianID *string
}

// Create makes a manual booking, confirmed at once (FR-BKG-05). It runs under
// the lock of the garage and the local day, so that two requests cannot take
// the last place (LLD 12.4): a full slot is refused with BOOKING_SLOT_FULL
// unless the staff member overbooks, which never lets two bookings hold one bay
// or one technician (D10).
func (uc *UseCase) Create(ctx context.Context, req CreateRequest) (BookingView, error) {
	jobIDs, description, err := checkBookingInput(req)
	if err != nil {
		return BookingView{}, toAppError("create booking", err)
	}

	if err := uc.jobs.CheckActive(ctx, req.GarageID, jobIDs); err != nil {
		return BookingView{}, toAppError("create booking", err)
	}

	settings, loc, err := uc.rules(ctx, req.GarageID)
	if err != nil {
		return BookingView{}, toAppError("create booking", err)
	}

	start := req.StartsAt.UTC()

	if err := uc.repo.LockDay(ctx, req.GarageID, domain.LocalDay(start, loc)); err != nil {
		return BookingView{}, toAppError("create booking", err)
	}

	res, err := uc.resourcesOf(ctx, req.GarageID, true)
	if err != nil {
		return BookingView{}, toAppError("create booking", err)
	}

	need, err := uc.needOf(ctx, settings, res, jobIDs)
	if err != nil {
		return BookingView{}, toAppError("create booking", err)
	}

	placed, err := uc.claim(ctx, claimInput{
		settings: settings, loc: loc, res: res, need: need, start: start, overbook: req.Overbook,
		bayID: req.BayID, technicianID: req.TechnicianID,
	})
	if err != nil {
		return BookingView{}, err
	}

	b := domain.NewStaffBooking(uuid.NewString(), req.GarageID, placed.slot.StartsAt, placed.slot.EndsAt, uc.now())
	b.JobIDs, b.Description = jobIDs, description
	b.BayID, b.TechnicianID = placed.bayID, placed.technicianID

	if err := uc.attachCustomer(ctx, b, req); err != nil {
		return BookingView{}, err
	}

	if err := uc.repo.CreateBooking(ctx, b); err != nil {
		return BookingView{}, toAppError("create booking", err)
	}

	if err := uc.record(ctx, req.ActorID, req.GarageID, ActionCreated, entityBooking, b.ID, nil, bookingAudit(b)); err != nil {
		return BookingView{}, err
	}

	if err := uc.publish(ctx, EventConfirmed, req.ActorID, OriginStaff, b); err != nil {
		return BookingView{}, err
	}

	return view(b, settings, loc), nil
}

// rules loads the garage's settings and time zone.
func (uc *UseCase) rules(ctx context.Context, garageID string) (domain.Settings, *time.Location, error) {
	loc, err := uc.location(ctx, garageID)
	if err != nil {
		return domain.Settings{}, nil, err
	}

	settings, err := uc.repo.GetSettings(ctx, garageID)
	if err != nil {
		return domain.Settings{}, nil, err
	}

	return settings, loc, nil
}

// canonicalJobIDs reads the ids of a request in their canonical form, so that
// one job in two letter cases is one job, and checks there are from 1 to 10.
func canonicalJobIDs(ids []string) ([]string, error) {
	canonical := make([]string, 0, len(ids))

	for _, id := range ids {
		parsed, err := uuid.Parse(id)
		if err != nil {
			return nil, &domain.FieldError{Field: "jobIds", Issue: apperror.IssueInvalid, Message: "jobIds are ids"}
		}

		canonical = append(canonical, parsed.String())
	}

	return domain.CheckJobIDs(canonical)
}

func checkBookingInput(req CreateRequest) ([]string, string, error) {
	jobIDs, err := canonicalJobIDs(req.JobIDs)
	if err != nil {
		return nil, "", err
	}

	description, err := domain.CheckDescription(req.Description)
	if err != nil {
		return nil, "", err
	}

	if req.StartsAt.IsZero() {
		return nil, "", &domain.FieldError{Field: fieldStartsAt, Issue: apperror.IssueRequired, Message: messageStartsAtRequired}
	}

	if req.CustomerID == "" && req.VehicleID == "" && strings.TrimSpace(req.Contact.Name) == "" {
		return nil, "", &domain.FieldError{
			Field: fieldContactName, Issue: apperror.IssueRequired, Message: "give a customer, a vehicle or a contact with a name",
		}
	}

	if utf8.RuneCountInString(strings.TrimSpace(req.Contact.Name)) > domain.MaxContactNameLength {
		return nil, "", &domain.FieldError{Field: fieldContactName, Issue: apperror.IssueTooLong, Message: "contact.name is too long"}
	}

	return jobIDs, description, nil
}

// attachCustomer fills the booking's customer, contact and vehicle from the
// customer and vehicle picked, or from the contact typed: a walk-in customer is
// then created at once (FR-CUS-01).
func (uc *UseCase) attachCustomer(ctx context.Context, b *domain.Booking, req CreateRequest) error {
	customer, vehicle, err := uc.pick(ctx, req)
	if err != nil {
		return err
	}

	if customer.ID == "" {
		customer, err = uc.walkIn(ctx, req)
		if err != nil {
			return err
		}
	}

	if vehicle.ID == "" {
		plate := strings.TrimSpace(req.VehiclePlate)
		if plate == "" {
			return toAppError("create booking", &domain.FieldError{
				Field: "vehiclePlate", Issue: apperror.IssueRequired, Message: "give a vehicle or its plate",
			})
		}

		vehicle, err = uc.customers.VehicleByPlate(ctx, b.GarageID, req.ActorID, customer.ID, plate)
		if err != nil {
			return toAppError("create booking", err)
		}
	}

	// The booking keeps a copy of who it is for, within the columns of the
	// booking: a customer's name may be longer than a booking's.
	b.CustomerID, b.VehicleID = &customer.ID, &vehicle.ID
	b.ContactName, b.ContactEmail, b.ContactPhone = clip(customer.Name, domain.MaxContactNameLength), customer.Email, customer.Phone
	b.VehiclePlate = clip(vehicle.Plate, domain.MaxVehiclePlateLength)

	if customer.Locale == "en" {
		b.Locale = "en"
	}

	return nil
}

// pick reads the customer and the vehicle the request names; each is empty when
// not named. A vehicle names its customer when the customer is not given.
func (uc *UseCase) pick(ctx context.Context, req CreateRequest) (CustomerView, VehicleView, error) {
	var (
		customer CustomerView
		vehicle  VehicleView
		err      error
	)

	if req.VehicleID != "" {
		vehicle, err = uc.customers.Vehicle(ctx, req.GarageID, req.VehicleID)
		if err != nil {
			return CustomerView{}, VehicleView{}, toAppError("create booking", err)
		}

		if !vehicle.Active {
			return CustomerView{}, VehicleView{}, toAppError("create booking", domain.ErrVehicleInactive)
		}

		if req.CustomerID != "" && req.CustomerID != vehicle.CustomerID {
			return CustomerView{}, VehicleView{}, apperror.Validation("vehicleId", apperror.IssueInvalid, "the vehicle belongs to another customer")
		}

		req.CustomerID = vehicle.CustomerID
	}

	if req.CustomerID != "" {
		customer, err = uc.customers.Customer(ctx, req.GarageID, req.CustomerID)
		if err != nil {
			return CustomerView{}, VehicleView{}, toAppError("create booking", err)
		}

		if !customer.Active {
			return CustomerView{}, VehicleView{}, toAppError("create booking", domain.ErrCustomerInactive)
		}
	}

	return customer, vehicle, nil
}

// walkIn creates the walk-in customer of a typed contact. The e-mail and the
// phone are checked here, and the customer module refuses one another customer
// of the garage already has.
func (uc *UseCase) walkIn(ctx context.Context, req CreateRequest) (CustomerView, error) {
	contact := Contact{Name: strings.TrimSpace(req.Contact.Name)}

	if v := strings.TrimSpace(req.Contact.Email); v != "" {
		normalized, err := email.Normalize(v)
		if err != nil {
			return CustomerView{}, apperror.Validation("contact.email", apperror.IssueInvalid, "contact.email is not an e-mail address")
		}

		contact.Email = normalized
	}

	if v := strings.TrimSpace(req.Contact.Phone); v != "" {
		normalized, err := phone.Normalize(v)
		if err != nil {
			return CustomerView{}, apperror.Validation("contact.phone", apperror.IssueInvalid, "contact.phone is not a phone number")
		}

		contact.Phone = normalized
	}

	customer, err := uc.customers.CreateWalkIn(ctx, req.GarageID, req.ActorID, contact)
	if err != nil {
		return CustomerView{}, toAppError("create walk-in customer", err)
	}

	return customer, nil
}

// ConfirmRequest is the input of Confirm.
type ConfirmRequest struct {
	GarageID  string
	BookingID string
	ActorID   string
	// BayID and TechnicianID set the booking's bay and technician when named
	// (Release 14.3); nil keeps them.
	BayID, TechnicianID *string
}

// Confirm moves a requested booking to confirmed. A booking whose customer is
// deactivated is refused until staff reactivate the customer (LLD 12.6, D7). A
// bay or technician named in the request is set, and refused when another
// booking holds it over the booking's interval.
func (uc *UseCase) Confirm(ctx context.Context, req ConfirmRequest) (BookingView, error) {
	if req.BayID != nil || req.TechnicianID != nil {
		// Placing a resource is a conflict check, under the lock of the day.
		if err := uc.lockDayOf(ctx, req.GarageID, req.BookingID); err != nil {
			return BookingView{}, err
		}
	}

	return uc.transition(ctx, req.GarageID, req.BookingID, req.ActorID, ActionConfirmed, func(b *domain.Booking) error {
		if err := b.Confirm(uc.now()); err != nil {
			return err
		}

		if err := uc.requireActiveCustomer(ctx, b); err != nil {
			return err
		}

		return uc.assign(ctx, b, req.BayID, req.TechnicianID)
	}, func(b *domain.Booking) error { return uc.publish(ctx, EventConfirmed, req.ActorID, OriginStaff, b) })
}

// lockDayOf takes the lock of the garage and the local day of the booking's
// start, the first lock of a change of its resources (LLD 12.4). The booking was
// read without a lock, so it is read again with its row locked, to see that it did
// not move to another day meanwhile.
func (uc *UseCase) lockDayOf(ctx context.Context, garageID, bookingID string) error {
	b, err := uc.find(ctx, garageID, bookingID, false)
	if err != nil {
		return err
	}

	loc, err := uc.location(ctx, garageID)
	if err != nil {
		return toAppError("lock booking day", err)
	}

	day := domain.LocalDay(b.StartsAt, loc)
	if err := uc.repo.LockDay(ctx, garageID, day); err != nil {
		return toAppError("lock booking day", err)
	}

	locked, err := uc.find(ctx, garageID, bookingID, true)
	if err != nil {
		return err
	}

	return uc.checkLockedDays(locked, loc, day)
}

// checkLockedDays returns bookingMoved unless the day of the booking's start,
// read under its row lock, is one of the days already locked. A day lock is never
// taken after a row lock, which would break the order of the locks and could
// deadlock with a move that holds that day and waits for the row; the whole
// request is run again instead, and finds the booking on its new day.
func (uc *UseCase) checkLockedDays(b *domain.Booking, loc *time.Location, locked ...time.Time) error {
	day := domain.LocalDay(b.StartsAt, loc)

	for _, l := range locked {
		if l.Equal(day) {
			return nil
		}
	}

	return bookingMoved()
}

// assign sets the bay and technician a request names on a booking that stays where
// it is, after checking that they are free over its interval. A request that names
// neither changes nothing. The caller holds the lock of the day.
func (uc *UseCase) assign(ctx context.Context, b *domain.Booking, bayID, technicianID *string) error {
	if bayID == nil && technicianID == nil {
		return nil
	}

	settings, loc, err := uc.rules(ctx, b.GarageID)
	if err != nil {
		return err
	}

	res, err := uc.resourcesOf(ctx, b.GarageID, true)
	if err != nil {
		return err
	}

	need, err := uc.needOf(ctx, settings, res, b.JobIDs)
	if err != nil {
		return err
	}

	placed, err := uc.claim(ctx, claimInput{
		settings: settings, loc: loc, res: res, need: need, start: b.StartsAt, moving: b, bayID: bayID, technicianID: technicianID,
	})
	if err != nil {
		return err
	}

	placed.place(b)

	return nil
}

// requireActiveCustomer returns domain.ErrCustomerInactive while the booking's
// customer is deactivated.
func (uc *UseCase) requireActiveCustomer(ctx context.Context, b *domain.Booking) error {
	if b.CustomerID == nil {
		return nil
	}

	customer, err := uc.customers.Customer(ctx, b.GarageID, *b.CustomerID)
	if err != nil {
		return err
	}

	if !customer.Active {
		return domain.ErrCustomerInactive
	}

	return nil
}

// Reject moves a requested booking to rejected, with a reason.
func (uc *UseCase) Reject(ctx context.Context, garageID, bookingID, actorID, reason string) (BookingView, error) {
	reason, err := domain.CheckReason(reason, true)
	if err != nil {
		return BookingView{}, toAppError("reject booking", err)
	}

	return uc.transition(ctx, garageID, bookingID, actorID, ActionRejected, func(b *domain.Booking) error {
		return b.Reject(reason)
	}, func(b *domain.Booking) error { return uc.publish(ctx, EventRejected, actorID, "", b) })
}

// MarkArrived moves a confirmed booking to arrived.
func (uc *UseCase) MarkArrived(ctx context.Context, garageID, bookingID, actorID string) (BookingView, error) {
	return uc.transition(ctx, garageID, bookingID, actorID, ActionArrived, func(b *domain.Booking) error {
		return b.MarkArrived(uc.now())
	})
}

// MarkNoShow moves a confirmed booking to no_show once its start has passed.
func (uc *UseCase) MarkNoShow(ctx context.Context, garageID, bookingID, actorID string) (BookingView, error) {
	return uc.transition(ctx, garageID, bookingID, actorID, ActionNoShow, func(b *domain.Booking) error {
		if err := b.MarkNoShow(uc.now()); err != nil {
			return err
		}

		uc.keyToContact(b)

		return nil
	}, func(b *domain.Booking) error { return uc.publish(ctx, EventNoShow, actorID, "", b) })
}

// keyToContact gives a booking made by staff the hash of its contact's e-mail
// when it has none, so that the no-show counts the contact's later public
// bookings are held to (D4): the hash is what the count is keyed by, and only a
// public booking has one from the start. It changes nothing else: a no-show is
// no open booking, so the per-contact limits do not see it.
func (uc *UseCase) keyToContact(b *domain.Booking) {
	if len(b.ContactHash) > 0 || b.ContactEmail == nil || len(uc.contactKey) == 0 {
		return
	}

	normalized, err := email.Normalize(*b.ContactEmail)
	if err != nil {
		return
	}

	b.ContactHash = domain.ContactHash(uc.contactKey, normalized)
}

// Cancel moves a requested or confirmed booking to cancelled, by staff.
func (uc *UseCase) Cancel(ctx context.Context, garageID, bookingID, actorID, reason string) (BookingView, error) {
	reason, err := domain.CheckReason(reason, false)
	if err != nil {
		return BookingView{}, toAppError("cancel booking", err)
	}

	return uc.transition(ctx, garageID, bookingID, actorID, ActionCancelled, func(b *domain.Booking) error {
		return b.Cancel(domain.ByStaff, reason)
	}, func(b *domain.Booking) error { return uc.publish(ctx, EventCancelled, actorID, "", b) })
}

// transition runs one status change on the booking row, locked, and records it;
// then runs each hook, which publishes the event of the change.
func (uc *UseCase) transition(
	ctx context.Context, garageID, bookingID, actorID, action string, apply func(*domain.Booking) error, then ...func(*domain.Booking) error,
) (BookingView, error) {
	b, err := uc.find(ctx, garageID, bookingID, true)
	if err != nil {
		return BookingView{}, err
	}

	before := bookingAudit(b)

	if err := apply(b); err != nil {
		return BookingView{}, toAppError(action, err)
	}

	return uc.save(ctx, garageID, actorID, action, b, before, then...)
}

func (uc *UseCase) save(
	ctx context.Context, garageID, actorID, action string, b *domain.Booking, before map[string]any, then ...func(*domain.Booking) error,
) (BookingView, error) {
	if err := uc.repo.SaveBooking(ctx, b); err != nil {
		return BookingView{}, toAppError(action, err)
	}

	if err := uc.record(ctx, actorID, garageID, action, entityBooking, b.ID, before, bookingAudit(b)); err != nil {
		return BookingView{}, err
	}

	for _, hook := range then {
		if err := hook(b); err != nil {
			return BookingView{}, err
		}
	}

	return uc.viewOf(ctx, garageID, b)
}

// RescheduleRequest is the input of Reschedule.
type RescheduleRequest struct {
	GarageID  string
	BookingID string
	ActorID   string
	StartsAt  time.Time
	Overbook  bool
	// BayID and TechnicianID are what the move names (Release 14.3, the grid's
	// :move): nil keeps the booking's own, "" clears it, an id sets it.
	BayID, TechnicianID *string
}

// Reschedule moves a requested or confirmed booking to another slot, bay or
// technician; staff can do it at any time before the booking arrives, and its
// status is kept. It takes the lock of the garage and the local day, both days in
// order when the move crosses days (LLD 12.4). A bay or technician that another
// booking holds over the new interval is refused: a named one with
// BOOKING_BAY_CONFLICT or BOOKING_TECHNICIAN_CONFLICT, the booking's own
// technician too (staff choose another), and a bay it kept with BOOKING_SLOT_FULL
// when no bay of the type is free. A move that changes nothing changes nothing,
// not even the reminder (D53); one that keeps the start and changes the bay or
// the technician is published like any other move.
func (uc *UseCase) Reschedule(ctx context.Context, req RescheduleRequest) (BookingView, error) {
	if req.StartsAt.IsZero() {
		return BookingView{}, toAppError("reschedule booking", &domain.FieldError{
			Field: fieldStartsAt, Issue: apperror.IssueRequired, Message: messageStartsAtRequired,
		})
	}

	settings, loc, err := uc.rules(ctx, req.GarageID)
	if err != nil {
		return BookingView{}, toAppError("reschedule booking", err)
	}

	current, err := uc.find(ctx, req.GarageID, req.BookingID, false)
	if err != nil {
		return BookingView{}, err
	}

	start := req.StartsAt.UTC()
	from, to := domain.LocalDay(current.StartsAt, loc), domain.LocalDay(start, loc)

	if err := uc.lockDays(ctx, req.GarageID, from, to); err != nil {
		return BookingView{}, toAppError("reschedule booking", err)
	}

	// Read again under the locks: the booking may have changed meanwhile.
	b, err := uc.find(ctx, req.GarageID, req.BookingID, true)
	if err != nil {
		return BookingView{}, err
	}

	// A move that came between the two reads put it on a day not locked.
	if err := uc.checkLockedDays(b, loc, from, to); err != nil {
		return BookingView{}, err
	}

	if err := b.CheckReschedulable(); err != nil {
		return BookingView{}, toAppError("reschedule booking", err)
	}

	// A move to the start the booking has, naming no bay and no technician, changes
	// nothing, the reminder included: it is neither cleared nor decided again.
	if start.Equal(b.StartsAt) && req.BayID == nil && req.TechnicianID == nil {
		return uc.viewOf(ctx, req.GarageID, b)
	}

	return uc.moveTo(ctx, req, settings, loc, b)
}

// moveTo places the locked booking b on the start and the resources req asks for
// and saves it, once Reschedule has found the move allowed and not a no-op.
func (uc *UseCase) moveTo(
	ctx context.Context, req RescheduleRequest, settings domain.Settings, loc *time.Location, b *domain.Booking,
) (BookingView, error) {
	start := req.StartsAt.UTC()

	res, err := uc.resourcesOf(ctx, req.GarageID, true)
	if err != nil {
		return BookingView{}, toAppError("reschedule booking", err)
	}

	need, err := uc.needOf(ctx, settings, res, b.JobIDs)
	if err != nil {
		return BookingView{}, toAppError("reschedule booking", err)
	}

	placed, err := uc.claim(ctx, claimInput{
		settings: settings, loc: loc, res: res, need: need, start: start, moving: b, overbook: req.Overbook,
		bayID: req.BayID, technicianID: req.TechnicianID,
	})
	if err != nil {
		return BookingView{}, err
	}

	before, previous := bookingAudit(b), b.StartsAt
	moved := !start.Equal(b.StartsAt)
	changes := placed.place(b)

	if !moved && !changes.any() {
		return uc.viewOf(ctx, req.GarageID, b)
	}

	if moved {
		if err := b.Reschedule(placed.slot.StartsAt, placed.slot.EndsAt, uc.now()); err != nil {
			return BookingView{}, toAppError("reschedule booking", err)
		}
	}

	return uc.save(ctx, req.GarageID, req.ActorID, ActionRescheduled, b, before, func(b *domain.Booking) error {
		return uc.publishRescheduled(ctx, req.ActorID, domain.ByStaff, previous, b, changes)
	})
}

// lockDays takes the locks of the garage and the two local days of a move, the
// earlier day first, so that two moves cannot wait for each other; a move within
// one day takes one lock.
func (uc *UseCase) lockDays(ctx context.Context, garageID string, from, to time.Time) error {
	if to.Before(from) {
		from, to = to, from
	}

	if err := uc.repo.LockDay(ctx, garageID, from); err != nil {
		return err
	}

	if to.Equal(from) {
		return nil
	}

	return uc.repo.LockDay(ctx, garageID, to)
}

func bookingAudit(b *domain.Booking) map[string]any {
	return map[string]any{
		"status": b.Status, "source": b.Source, "starts_at": b.StartsAt, "ends_at": b.EndsAt,
		"customer_id": b.CustomerID, "vehicle_id": b.VehicleID, "job_ids": b.JobIDs,
		"status_reason": b.StatusReason, "cancelled_by": b.CancelledBy, "confirmed_at": b.ConfirmedAt,
		"arrived_at": b.ArrivedAt, "rescheduled_at": b.RescheduledAt, "bay_id": b.BayID, "technician_id": b.TechnicianID,
	}
}

// clip keeps the first n characters of s.
func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}

	return string([]rune(s)[:n])
}
