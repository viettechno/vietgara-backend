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

	out := make([]BookingView, len(bookings))
	for i, b := range bookings {
		out[i] = view(b, settings, loc)
	}

	return &ListResult{Bookings: out, Timezone: loc.String()}, nil
}

// Get returns one booking.
func (uc *UseCase) Get(ctx context.Context, garageID, bookingID string) (BookingView, error) {
	b, err := uc.find(ctx, garageID, bookingID, false)
	if err != nil {
		return BookingView{}, err
	}

	return uc.viewOf(ctx, garageID, b)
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

	return view(b, settings, loc), nil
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
}

// Create makes a manual booking, confirmed at once (FR-BKG-05). It runs under
// the lock of the garage and the local day, so that two requests cannot take
// the last place (LLD 12.4): a full slot is refused with BOOKING_SLOT_FULL
// unless the staff member overbooks.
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

	slot, err := uc.claimSlot(ctx, settings, loc, start, "", req.Overbook)
	if err != nil {
		return BookingView{}, err
	}

	b := domain.NewStaffBooking(uuid.NewString(), req.GarageID, slot.StartsAt, slot.EndsAt, uc.now())
	b.JobIDs, b.Description = jobIDs, description

	if err := uc.attachCustomer(ctx, b, req); err != nil {
		return BookingView{}, err
	}

	if err := uc.repo.CreateBooking(ctx, b); err != nil {
		return BookingView{}, toAppError("create booking", err)
	}

	if err := uc.record(ctx, req.ActorID, req.GarageID, ActionCreated, entityBooking, b.ID, nil, bookingAudit(b)); err != nil {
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

// claimSlot checks that start is a start of the slot list and that the slot has
// a free place (ignoring the booking exclude, which is being moved), unless
// overbook. The caller holds the lock of the day.
func (uc *UseCase) claimSlot(
	ctx context.Context, settings domain.Settings, loc *time.Location, start time.Time, exclude string, overbook bool,
) (domain.Slot, error) {
	slot, err := uc.slotAt(ctx, settings, loc, start)
	if err != nil {
		return domain.Slot{}, err
	}

	taken, err := uc.repo.CountHeld(ctx, settings.GarageID, slot.StartsAt, slot.EndsAt, uc.now(), exclude)
	if err != nil {
		return domain.Slot{}, toAppError("count bookings", err)
	}

	if taken >= settings.CapacityPerSlot && !overbook {
		return domain.Slot{}, uc.slotFull(ctx, settings, loc, slot.StartsAt, exclude)
	}

	return slot, nil
}

func checkBookingInput(req CreateRequest) ([]string, string, error) {
	// The ids in their canonical form, so that one job in two letter cases is
	// one job.
	canonical := make([]string, 0, len(req.JobIDs))

	for _, id := range req.JobIDs {
		parsed, err := uuid.Parse(id)
		if err != nil {
			return nil, "", &domain.FieldError{Field: "jobIds", Issue: apperror.IssueInvalid, Message: "jobIds are ids"}
		}

		canonical = append(canonical, parsed.String())
	}

	jobIDs, err := domain.CheckJobIDs(canonical)
	if err != nil {
		return nil, "", err
	}

	description, err := domain.CheckDescription(req.Description)
	if err != nil {
		return nil, "", err
	}

	if req.StartsAt.IsZero() {
		return nil, "", &domain.FieldError{Field: "startsAt", Issue: apperror.IssueRequired, Message: "startsAt is required"}
	}

	if req.CustomerID == "" && req.VehicleID == "" && strings.TrimSpace(req.Contact.Name) == "" {
		return nil, "", &domain.FieldError{
			Field: "contact.name", Issue: apperror.IssueRequired, Message: "give a customer, a vehicle or a contact with a name",
		}
	}

	if utf8.RuneCountInString(strings.TrimSpace(req.Contact.Name)) > domain.MaxContactNameLength {
		return nil, "", &domain.FieldError{Field: "contact.name", Issue: apperror.IssueTooLong, Message: "contact.name is too long"}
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

// Confirm moves a requested booking to confirmed.
func (uc *UseCase) Confirm(ctx context.Context, garageID, bookingID, actorID string) (BookingView, error) {
	return uc.transition(ctx, garageID, bookingID, actorID, ActionConfirmed, func(b *domain.Booking) error {
		return b.Confirm(uc.now())
	})
}

// Reject moves a requested booking to rejected, with a reason.
func (uc *UseCase) Reject(ctx context.Context, garageID, bookingID, actorID, reason string) (BookingView, error) {
	reason, err := domain.CheckReason(reason, true)
	if err != nil {
		return BookingView{}, toAppError("reject booking", err)
	}

	return uc.transition(ctx, garageID, bookingID, actorID, ActionRejected, func(b *domain.Booking) error {
		return b.Reject(reason)
	})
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
		return b.MarkNoShow(uc.now())
	})
}

// Cancel moves a requested or confirmed booking to cancelled, by staff.
func (uc *UseCase) Cancel(ctx context.Context, garageID, bookingID, actorID, reason string) (BookingView, error) {
	reason, err := domain.CheckReason(reason, false)
	if err != nil {
		return BookingView{}, toAppError("cancel booking", err)
	}

	return uc.transition(ctx, garageID, bookingID, actorID, ActionCancelled, func(b *domain.Booking) error {
		return b.Cancel(domain.ByStaff, reason)
	})
}

// transition runs one status change on the booking row, locked, and records it.
func (uc *UseCase) transition(
	ctx context.Context, garageID, bookingID, actorID, action string, apply func(*domain.Booking) error,
) (BookingView, error) {
	b, err := uc.find(ctx, garageID, bookingID, true)
	if err != nil {
		return BookingView{}, err
	}

	before := bookingAudit(b)

	if err := apply(b); err != nil {
		return BookingView{}, toAppError(action, err)
	}

	return uc.save(ctx, garageID, actorID, action, b, before)
}

func (uc *UseCase) save(ctx context.Context, garageID, actorID, action string, b *domain.Booking, before map[string]any) (BookingView, error) {
	if err := uc.repo.SaveBooking(ctx, b); err != nil {
		return BookingView{}, toAppError(action, err)
	}

	if err := uc.record(ctx, actorID, garageID, action, entityBooking, b.ID, before, bookingAudit(b)); err != nil {
		return BookingView{}, err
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
}

// Reschedule moves a requested or confirmed booking to another slot; staff can
// do it at any time before the booking arrives, and its status is kept. It
// takes the lock of the garage and the local day, both days in order when the
// move crosses days (LLD 12.4).
func (uc *UseCase) Reschedule(ctx context.Context, req RescheduleRequest) (BookingView, error) {
	if req.StartsAt.IsZero() {
		return BookingView{}, toAppError("reschedule booking", &domain.FieldError{
			Field: "startsAt", Issue: apperror.IssueRequired, Message: "startsAt is required",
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

	if to.Before(from) {
		from, to = to, from
	}

	// The earlier day first, and a move within one day takes one lock.
	days := []time.Time{from}
	if !to.Equal(from) {
		days = append(days, to)
	}

	for _, day := range days {
		if err := uc.repo.LockDay(ctx, req.GarageID, day); err != nil {
			return BookingView{}, toAppError("reschedule booking", err)
		}
	}

	// Read again under the locks: the booking may have changed meanwhile.
	b, err := uc.find(ctx, req.GarageID, req.BookingID, true)
	if err != nil {
		return BookingView{}, err
	}

	if err := b.CheckReschedulable(); err != nil {
		return BookingView{}, toAppError("reschedule booking", err)
	}

	slot, err := uc.claimSlot(ctx, settings, loc, start, b.ID, req.Overbook)
	if err != nil {
		return BookingView{}, err
	}

	before := bookingAudit(b)

	if err := b.Reschedule(slot.StartsAt, slot.EndsAt, uc.now()); err != nil {
		return BookingView{}, toAppError("reschedule booking", err)
	}

	return uc.save(ctx, req.GarageID, req.ActorID, ActionRescheduled, b, before)
}

func bookingAudit(b *domain.Booking) map[string]any {
	return map[string]any{
		"status": b.Status, "source": b.Source, "starts_at": b.StartsAt, "ends_at": b.EndsAt,
		"customer_id": b.CustomerID, "vehicle_id": b.VehicleID, "job_ids": b.JobIDs,
		"status_reason": b.StatusReason, "cancelled_by": b.CancelledBy, "confirmed_at": b.ConfirmedAt,
		"arrived_at": b.ArrivedAt, "rescheduled_at": b.RescheduledAt,
	}
}

// clip keeps the first n characters of s.
func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}

	return string([]rune(s)[:n])
}
