// Package usecase contains the application use cases of the Booking module
// (HLD module #19): the settings and holidays, the slots computed from them and
// the staff side of bookings (FR-BKG-01, 02, 05). Every method that touches a
// garage's rows expects to run inside a garage-scoped transaction (see
// middleware.Garage), so row-level security applies and a refused request
// leaves nothing behind.
package usecase

import (
	"context"
	"time"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/internal/platform/audit"
)

// Interval is the span of a booking that holds a place.
type Interval struct {
	StartsAt time.Time
	EndsAt   time.Time
}

// Repository defines the persistence contract of the module. The tables are
// garage-scoped by row-level security.
type Repository interface {
	// GetSettings returns the garage's settings, the defaults when it has none.
	GetSettings(ctx context.Context, garageID string) (domain.Settings, error)
	// SaveSettings inserts or replaces the garage's settings; a slug another
	// garage uses returns domain.ErrSlugTaken.
	SaveSettings(ctx context.Context, s domain.Settings) error

	// ListBlocked returns the garage's blocked periods, oldest start first;
	// those that ended before endingAfter are left out when it is not nil.
	ListBlocked(ctx context.Context, garageID string, endingAfter *time.Time) ([]domain.BlockedPeriod, error)
	// BlockedOverlapping returns the blocked periods that overlap [from, to).
	BlockedOverlapping(ctx context.Context, garageID string, from, to time.Time) ([]domain.BlockedPeriod, error)
	// FindBlocked returns one period, or domain.ErrBlockedNotFound.
	FindBlocked(ctx context.Context, garageID, id string) (*domain.BlockedPeriod, error)
	// CreateBlocked inserts the period; it fills ID and times.
	CreateBlocked(ctx context.Context, p *domain.BlockedPeriod) error
	// UpdateBlocked replaces the period's start, end and reason.
	UpdateBlocked(ctx context.Context, p *domain.BlockedPeriod) error
	// DeleteBlocked removes the period, or returns domain.ErrBlockedNotFound.
	DeleteBlocked(ctx context.Context, garageID, id string) error

	// CreateBooking inserts the booking (whose ID the caller generated) and
	// fills its times.
	CreateBooking(ctx context.Context, b *domain.Booking) error
	// FindBooking returns the booking, or domain.ErrBookingNotFound; forUpdate
	// locks its row until the transaction ends.
	FindBooking(ctx context.Context, garageID, id string, forUpdate bool) (*domain.Booking, error)
	// SaveBooking writes every mutable column of the booking.
	SaveBooking(ctx context.Context, b *domain.Booking) error
	// ListBookings returns the bookings starting in [from, to), earliest
	// first; with an empty status, every status but pending_verification.
	ListBookings(ctx context.Context, garageID string, from, to time.Time, status domain.Status) ([]*domain.Booking, error)

	// HeldIntervals returns the intervals of the bookings that hold a place
	// and overlap [from, to): requested, confirmed, arrived or converted
	// bookings, and unverified ones whose hold is still live at now. The
	// booking excludeID (empty for none) is left out: it is being moved.
	HeldIntervals(ctx context.Context, garageID string, from, to, now time.Time, excludeID string) ([]Interval, error)
	// AnonymizeCustomer replaces the contact details, the plate and the
	// description of the customer's bookings with placeholders. Idempotent.
	AnonymizeCustomer(ctx context.Context, garageID, customerID string) error
	// CountHeld counts the bookings that hold a place and overlap [start, end),
	// leaving out the booking excludeID (empty for none).
	CountHeld(ctx context.Context, garageID string, start, end, now time.Time, excludeID string) (int, error)
	// LockDay takes a transaction-scoped advisory lock on the garage and the
	// local day, waiting for it, so that two requests cannot take the last place
	// of a day (LLD 12.4).
	LockDay(ctx context.Context, garageID string, day time.Time) error
}

// GarageReader gives Booking what it needs of the garage.
type GarageReader interface {
	// Timezone returns the garage's IANA time zone name.
	Timezone(ctx context.Context, garageID string) (string, error)
}

// CustomerView is a customer as Booking reads it.
type CustomerView struct {
	ID     string
	Name   string
	Email  *string
	Phone  *string
	Locale string
	Active bool
}

// VehicleView is a vehicle as Booking reads it.
type VehicleView struct {
	ID         string
	CustomerID string
	Plate      string
	Active     bool
}

// Contact is a person typed into a manual booking.
type Contact struct {
	Name  string
	Email string
	Phone string
}

// Customers is the port to the Customer module, implemented in cmd/server.
type Customers interface {
	// Customer returns the garage's live customer, or domain.ErrCustomerNotFound.
	Customer(ctx context.Context, garageID, customerID string) (CustomerView, error)
	// Vehicle returns the garage's live vehicle, or domain.ErrVehicleNotFound.
	Vehicle(ctx context.Context, garageID, vehicleID string) (VehicleView, error)
	// CreateWalkIn creates a customer with no user (FR-CUS-01); an e-mail or a
	// phone another customer has is refused with the customer module's error.
	CreateWalkIn(ctx context.Context, garageID, actorID string, c Contact) (CustomerView, error)
	// VehicleByPlate returns the customer's vehicle with the plate, creating it
	// when the customer has none.
	VehicleByPlate(ctx context.Context, garageID, actorID, customerID, plate string) (VehicleView, error)
}

// Jobs is the port to the job catalogue, implemented in cmd/server.
type Jobs interface {
	// CheckActive returns domain.ErrJobNotFound for an id that is no job of the
	// garage, and domain.ErrJobInactive for a deactivated one.
	CheckActive(ctx context.Context, garageID string, ids []string) error
}

// AuditLogger records audited changes in the caller's transaction (Security
// Architecture Section 7).
type AuditLogger interface {
	Record(ctx context.Context, e audit.Entry) error
}

type clock func() time.Time
