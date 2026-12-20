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
	"github.com/viettechno/vietgara-backend/pkg/baytype"
)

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

	// HeldIntervals returns the bookings that hold a place and overlap [from,
	// to): requested, confirmed, arrived or converted bookings, and unverified
	// ones whose hold is still live at now, with their bay and technician. The
	// booking excludeID (empty for none) is left out: it is being moved.
	HeldIntervals(ctx context.Context, garageID string, from, to, now time.Time, excludeID string) ([]domain.Held, error)
	// AnonymizeCustomer replaces the contact details, the plate and the
	// description of the customer's bookings with placeholders. Idempotent.
	AnonymizeCustomer(ctx context.Context, garageID, customerID string) error
	// LockDay takes a transaction-scoped advisory lock on the garage and the
	// local day, waiting for it, so that two requests cannot take the last place
	// of a day (LLD 12.4).
	LockDay(ctx context.Context, garageID string, day time.Time) error

	// ListBays returns the garage's bays by sort order and name; inactive ones
	// only when asked.
	ListBays(ctx context.Context, garageID string, includeInactive bool) ([]domain.Bay, error)
	// ActiveBays returns the garage's active bays by sort order and name. With
	// share it takes a shared row lock on them, so that a bay cannot be
	// deactivated while a booking is being placed on it.
	ActiveBays(ctx context.Context, garageID string, share bool) ([]domain.Bay, error)
	// FindBay returns the bay, or domain.ErrBayNotFound; forUpdate locks its row
	// until the transaction ends.
	FindBay(ctx context.Context, garageID, id string, forUpdate bool) (*domain.Bay, error)
	// CreateBay inserts the bay (whose ID the caller generated) and fills its
	// times; a name another bay of the garage has returns domain.ErrBayNameTaken.
	CreateBay(ctx context.Context, b *domain.Bay) error
	// SaveBay writes every mutable column of the bay: name, type, is_active and
	// sort_order.
	SaveBay(ctx context.Context, b *domain.Bay) error
	// FutureBookingIDsOfBay returns up to limit ids of the bookings that hold the
	// bay and have not ended at now, soonest first (R6).
	FutureBookingIDsOfBay(ctx context.Context, garageID, bayID string, now time.Time, limit int) ([]string, error)

	// LockContact takes a transaction-scoped advisory lock on a contact, waiting
	// for it: it serializes the per-contact limits of one e-mail across every
	// garage, and is always taken before the lock of a day (LLD 12.4).
	LockContact(ctx context.Context, contactHash []byte) error
	// CountOpen counts the garage's verified open bookings of the contact:
	// requested or confirmed and starting after asOf, leaving out the booking
	// excludeID (empty for none).
	CountOpen(ctx context.Context, garageID string, contactHash []byte, excludeID string, asOf time.Time) (int, error)
	// CountOpenPlatform counts the same bookings across every garage, through a
	// SECURITY DEFINER function, since the caller sees one garage only.
	CountOpenPlatform(ctx context.Context, contactHash []byte, excludeID string, asOf time.Time) (int, error)
	// CountNoShows counts the contact's no-show bookings in the garage (D4).
	CountNoShows(ctx context.Context, garageID string, contactHash []byte) (int, error)
	// BookingIDsOfCustomer lists the ids of the customer's bookings.
	BookingIDsOfCustomer(ctx context.Context, garageID, customerID string) ([]string, error)
	// FindBookingByDocument returns the booking that was converted to the quote
	// or repair order, or domain.ErrBookingNotFound.
	FindBookingByDocument(ctx context.Context, garageID, documentType, documentID string) (*domain.Booking, error)

	// ReminderGarages lists the garages with a confirmed, not yet reminded
	// booking that starts within the next 24 hours of asOf, through a SECURITY
	// DEFINER function: the reminder job runs across garages (FR-BKG-06).
	ReminderGarages(ctx context.Context, asOf time.Time) ([]string, error)
	// ListReminderCandidates returns the garage's confirmed bookings that start
	// in (asOf, asOf + 24 h] and have no reminder yet; Booking.ReminderDue decides
	// which of them get one (D13, D27).
	ListReminderCandidates(ctx context.Context, garageID string, asOf time.Time) ([]*domain.Booking, error)
	// MarkReminded sets reminder_sent_at, which only a confirmed booking with no
	// reminder yet takes; it reports whether it did.
	MarkReminded(ctx context.Context, garageID, bookingID string, at time.Time) (bool, error)

	// FindGarageBySlug resolves a public page address to its garage, when its
	// booking is switched on; otherwise domain.ErrPageNotFound. No tenant is in
	// scope: it uses a SECURITY DEFINER function.
	FindGarageBySlug(ctx context.Context, slug string) (string, error)
	// FindGarageOfBooking resolves a booking id to its garage, or
	// domain.ErrBookingNotFound (a SECURITY DEFINER function, like the one above).
	FindGarageOfBooking(ctx context.Context, bookingID string) (string, error)
	// FindOwnerGarages lists, by name, the garages of the owner whose chain page
	// has the slug and whose booking is switched on (a SECURITY DEFINER function).
	FindOwnerGarages(ctx context.Context, slug string) ([]string, error)
	// TryLockJob takes a transaction-scoped advisory lock on the job's name
	// without waiting, and says whether it got it: a second instance running the
	// job at the same time skips it.
	TryLockJob(ctx context.Context, name string) (bool, error)
	// DeleteExpiredUnverified deletes the unverified bookings whose hold ended
	// before cutoff and returns how many (a SECURITY DEFINER function: the job
	// runs across garages).
	DeleteExpiredUnverified(ctx context.Context, cutoff time.Time) (int, error)

	// GetOwnerPage returns the owner's chain page slug, empty when none. The
	// caller's transaction is scoped to the owner.
	GetOwnerPage(ctx context.Context, ownerUserID string) (string, error)
	// SaveOwnerPage sets the owner's slug, or removes the page when it is empty;
	// a slug another owner uses returns domain.ErrOwnerSlugTaken.
	SaveOwnerPage(ctx context.Context, ownerUserID, slug string) error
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
	// InactiveIDs returns the ids among customerIDs of the garage's live
	// customers that are deactivated.
	InactiveIDs(ctx context.Context, garageID string, customerIDs []string) (map[string]bool, error)
	// Vehicle returns the garage's live vehicle, or domain.ErrVehicleNotFound.
	Vehicle(ctx context.Context, garageID, vehicleID string) (VehicleView, error)
	// CreateWalkIn creates a customer with no user (FR-CUS-01); an e-mail or a
	// phone another customer has is refused with the customer module's error.
	CreateWalkIn(ctx context.Context, garageID, actorID string, c Contact) (CustomerView, error)
	// VehicleByPlate returns the customer's vehicle with the plate, creating it
	// when the customer has none.
	VehicleByPlate(ctx context.Context, garageID, actorID, customerID, plate string) (VehicleView, error)
}

// JobView is a job as Booking reads it.
type JobView struct {
	ID              string
	Name            string
	Category        string
	DurationMinutes int
	// BayType is the type of bay the job needs, baytype.None when it needs none
	// (Release 14.3).
	BayType baytype.Type
	// LaborPrice is the job's labor charge; Booking shows it only when the
	// garage has switched on reference prices (D12).
	LaborPrice int64
}

// Jobs is the port to the job catalogue, implemented in cmd/server.
type Jobs interface {
	// CheckActive returns domain.ErrJobNotFound for an id that is no job of the
	// garage, and domain.ErrJobInactive for a deactivated one.
	CheckActive(ctx context.Context, garageID string, ids []string) error
	// Active lists the garage's active jobs by name.
	Active(ctx context.Context, garageID string) ([]JobView, error)
	// Named returns the jobs with the ids, active or not, in the order asked; an
	// id that is no job of the garage is left out.
	Named(ctx context.Context, garageID string, ids []string) ([]JobView, error)
	// Needs returns the duration and bay type of the garage's live jobs among ids,
	// in one read; an id that is no job of the garage is left out, and the order is
	// not defined.
	Needs(ctx context.Context, garageID string, ids []string) ([]JobNeedView, error)
}

// JobNeedView is what a booking asks of the garage for a job (Release 14.3): the
// only part of a job that placing it needs.
type JobNeedView struct {
	ID              string
	DurationMinutes int
	// BayType is baytype.None when the job needs no bay.
	BayType baytype.Type
}

// Technicians is the port to Tenant that says who can be the technician of a
// booking: any active member of the garage's staff, the owner included (R2).
type Technicians interface {
	// Active reports whether the user is an active member of the garage's staff.
	Active(ctx context.Context, garageID, userID string) (bool, error)
}

// DocumentRequest is the quote or repair order a booking converts to
// (FR-BKG-07).
type DocumentRequest struct {
	GarageID string
	ActorID  string
	// Type is domain.DocumentQuote or domain.DocumentRepairOrder.
	Type       string
	CustomerID string
	VehicleID  string
	// JobIDs are the booking's jobs: each becomes a labor line at the job's
	// current price, with its suggested parts at their current prices, the same
	// expansion as the job picker (FR-CAT-06, FR-CAT-08).
	JobIDs []string
	// Note is the booking's description, the quote's note. A repair order has no
	// note.
	Note string
	// TechnicianID is the booking's technician, empty when it has none. A repair
	// order assigns them to each of its labor lines (R5); a quote has no
	// technician.
	TechnicianID string
}

// DocumentCreator creates the document of a conversion in the caller's
// transaction, so that it commits or rolls back with the booking. It is
// implemented in cmd/server over the Quote and Repair Order use cases; the
// document counts against the plan's daily limit, and a refusal of the limit is
// returned as it is.
type DocumentCreator interface {
	// Create returns the id of the new document.
	Create(ctx context.Context, req DocumentRequest) (string, error)
}

// DocumentRef names a quote or repair order.
type DocumentRef struct {
	// Type is domain.DocumentQuote or domain.DocumentRepairOrder.
	Type string
	ID   string
}

// Visit is the progress of the document a converted booking became
// (FR-BKG-11, LLD 12.9).
type Visit struct {
	// Document is where the status comes from: the repair order, or the quote
	// while it has not become a repair order.
	Document DocumentRef
	// Status is for a repair order waiting, in_service, done or cancelled; for a
	// quote its own status.
	Status string
}

// VisitStatusReader reads the progress of converted bookings' documents,
// implemented in cmd/server over the Repair Order and Quote modules.
type VisitStatusReader interface {
	// Visits returns the visit of each document that exists, in one batch; a
	// quote that became a repair order is followed through it.
	Visits(ctx context.Context, garageID string, documents []DocumentRef) (map[DocumentRef]Visit, error)
	// SourceQuote returns the quote a repair order was made from, empty when it
	// was not made from one.
	SourceQuote(ctx context.Context, garageID, repairOrderID string) (string, error)
}

// ReminderMailer sends the reminder e-mail of a booking through Notification.
type ReminderMailer interface {
	// SendReminder e-mails the reminder (essential; a garage can switch it off).
	// It reports whether the e-mail went out; when it did not (switched off, the
	// plan has no booking, no address, suppressed) the skip is logged. An error
	// means neither happened and the reminder is tried again.
	SendReminder(ctx context.Context, garageID, bookingID string) (sent bool, err error)
}

// EventPublisher writes events to the outbox in the caller's transaction.
type EventPublisher interface {
	Publish(ctx context.Context, eventType, garageID, userID string, payload any) error
}

// Photos is the port to the file registry for the photos of a booking (D6).
type Photos interface {
	// Count returns how many photos the booking has.
	Count(ctx context.Context, garageID, bookingID string) (int, error)
	// IDs returns the file ids of the booking's photos, oldest first.
	IDs(ctx context.Context, garageID, bookingID string) ([]string, error)
	// Add stores a photo of the booking; an unsupported or oversize file returns
	// domain.ErrPhotoRejected.
	Add(ctx context.Context, garageID, bookingID string, content []byte, contentType string) error
	// Delete removes the photos of the bookings (D43), objects included.
	Delete(ctx context.Context, garageID string, bookingIDs []string) error
}

// Transactor runs fn in a transaction scoped to a garage, or to a user. The
// public calls have no session, so they open their own once the garage is known.
type Transactor interface {
	InGarage(ctx context.Context, garageID string, fn func(ctx context.Context) error) error
	// Run runs fn in a transaction with no garage or user in scope, for the job
	// that works across garages.
	Run(ctx context.Context, fn func(ctx context.Context) error) error
}

// PageGarage is what the public page says of a garage.
type PageGarage struct {
	Name     string
	Address  string
	Phone    string
	LogoURL  string
	Timezone string
	// Slug is the garage's booking-page address, set by the booking use case
	// from its settings: Pages does not know it.
	Slug string
	// Bookable is set when the garage can take bookings now: it is active, its
	// licence is not locked and its plan includes the feature booking.
	Bookable bool
}

// Pages is the port to the garage for the public page, implemented in
// cmd/server over Tenant and License. It runs in the garage's transaction.
type Pages interface {
	Page(ctx context.Context, garageID string) (PageGarage, error)
}

// Owners is the port to Tenant for the owner's chain page.
type Owners interface {
	// OwnerGarageIDs lists every garage of the owner, active or not.
	OwnerGarageIDs(ctx context.Context, ownerUserID string) ([]string, error)
}

// ResolveRequest is a verified public booking to match to a customer.
type ResolveRequest struct {
	GarageID string
	Name     string
	// Email is verified and normalized; Phone is only typed, normalized, and may
	// be empty.
	Email  string
	Phone  string
	Locale string
	// Plate is the vehicle's plate as stored on the booking.
	Plate string
}

// Resolved is the customer and vehicle of a public booking (LLD 12.6, D7).
type Resolved struct {
	CustomerID string
	// VehicleID is empty when the plate belongs to a vehicle of another customer:
	// the booking keeps the plate and no vehicle.
	VehicleID string
	// PhoneOwnerID is the customer that owns the typed phone, when it was not
	// attached (D35).
	PhoneOwnerID string
	// Deactivated is set when the customer found by the e-mail is deactivated.
	Deactivated bool
}

// CustomerResolver is the port to the Customer module that finds or creates the
// walk-in customer and vehicle of a verified public booking.
type CustomerResolver interface {
	Resolve(ctx context.Context, req ResolveRequest) (Resolved, error)
}

// OTPStore keeps the verification codes (Redis, or memory without it).
type OTPStore interface {
	Get(ctx context.Context, key string) (*domain.OTP, error)
	// Put stores the code until it expires, replacing any previous one.
	Put(ctx context.Context, key string, otp *domain.OTP) error
	// IncrementAttempts counts a wrong code and returns the total.
	IncrementAttempts(ctx context.Context, key string) (int, error)
	Delete(ctx context.Context, key string) error
}

// CodeMail is the verification e-mail of a public booking.
type CodeMail struct {
	GarageID  string
	BookingID string
	Name      string
	Email     string
	Locale    string
	Code      string
	// Minutes is how long the code is valid.
	Minutes int
}

// CodeMailer sends the verification e-mail in process (D16), implemented over
// Notification.
type CodeMailer interface {
	// Deliverable reports whether the address can receive e-mail, that is, is not
	// suppressed after a bounce or a complaint. It sends nothing, so that a booking
	// can be refused before it commits.
	Deliverable(ctx context.Context, email string) (bool, error)
	// SendCode sends the e-mail. An error means it did not go out.
	SendCode(ctx context.Context, mail CodeMail) error
}

// Captcha is Cloudflare Turnstile (D22).
type Captcha interface {
	// Enabled is false when no secret is configured: the captcha is off.
	Enabled() bool
	// Verify reports whether the token solved the challenge for the address.
	Verify(ctx context.Context, token, remoteIP string) (bool, error)
}

// Bursts counts creations in Redis, or in memory without it, and remembers where
// the captcha is on (D22).
type Bursts interface {
	// Hit counts one hit under key and returns how many fall in the last window
	// (a rolling one), including it.
	Hit(ctx context.Context, key string, window time.Duration) (int, error)
	// TryHit adds one hit under key unless the last window already holds limit
	// of them, as one step that no other hit can come between. It reports
	// whether it added one, and returns the token Release takes it back with.
	TryHit(ctx context.Context, key string, window time.Duration, limit int) (token string, ok bool, err error)
	// Release takes back a hit TryHit added.
	Release(ctx context.Context, key, token string) error
	// Set turns a flag on for ttl; Has reads it.
	Set(ctx context.Context, key string, ttl time.Duration) error
	Has(ctx context.Context, key string) (bool, error)
}

// AuditLogger records audited changes in the caller's transaction (Security
// Architecture Section 7).
type AuditLogger interface {
	Record(ctx context.Context, e audit.Entry) error
}

type clock func() time.Time
