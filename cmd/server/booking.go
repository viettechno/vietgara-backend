package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/redis/go-redis/v9"

	bookingDomain "github.com/viettechno/vietgara-backend/internal/booking/domain"
	bookingHandler "github.com/viettechno/vietgara-backend/internal/booking/handler"
	bookingRepository "github.com/viettechno/vietgara-backend/internal/booking/repository"
	bookingUsecase "github.com/viettechno/vietgara-backend/internal/booking/usecase"
	catalogueDomain "github.com/viettechno/vietgara-backend/internal/catalogue/domain"
	catalogueUsecase "github.com/viettechno/vietgara-backend/internal/catalogue/usecase"
	customerDomain "github.com/viettechno/vietgara-backend/internal/customer/domain"
	customerRepository "github.com/viettechno/vietgara-backend/internal/customer/repository"
	customerUsecase "github.com/viettechno/vietgara-backend/internal/customer/usecase"
	fileUsecase "github.com/viettechno/vietgara-backend/internal/file/usecase"
	identityDomain "github.com/viettechno/vietgara-backend/internal/identity/domain"
	identityUsecase "github.com/viettechno/vietgara-backend/internal/identity/usecase"
	"github.com/viettechno/vietgara-backend/internal/middleware"
	notificationUsecase "github.com/viettechno/vietgara-backend/internal/notification/usecase"
	"github.com/viettechno/vietgara-backend/internal/platform/access"
	"github.com/viettechno/vietgara-backend/internal/platform/audit"
	"github.com/viettechno/vietgara-backend/internal/platform/feature"
	"github.com/viettechno/vietgara-backend/internal/platform/outbox"
	"github.com/viettechno/vietgara-backend/internal/platform/turnstile"
	quoteDomain "github.com/viettechno/vietgara-backend/internal/quote/domain"
	quoteRepository "github.com/viettechno/vietgara-backend/internal/quote/repository"
	quoteUsecase "github.com/viettechno/vietgara-backend/internal/quote/usecase"
	repairorderDomain "github.com/viettechno/vietgara-backend/internal/repairorder/domain"
	repairorderRepository "github.com/viettechno/vietgara-backend/internal/repairorder/repository"
	repairorderUsecase "github.com/viettechno/vietgara-backend/internal/repairorder/usecase"
	tenantDomain "github.com/viettechno/vietgara-backend/internal/tenant/domain"
	tenantRepo "github.com/viettechno/vietgara-backend/internal/tenant/repository"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

// bookingModule is the wired Booking module (HLD module #19): the settings and
// holidays, the slots, the staff side of bookings (Release 14.0), and the public
// booking page, the owner's chain page and the cleanup of unverified bookings
// (Release 14.1).
type bookingModule struct {
	uc       *bookingUsecase.UseCase
	public   *bookingUsecase.PublicUseCase
	reminder *bookingUsecase.ReminderJob
	settings *bookingHandler.SettingsServer
	server   *bookingHandler.Server
	bays     *bookingHandler.BayServer
	pages    *bookingHandler.PublicServer
	owner    *bookingHandler.OwnerServer
}

// bookingDeps are what the module reads of the other modules and of the
// infrastructure.
type bookingDeps struct {
	repo         *bookingRepository.PostgresRepository
	quotes       *quoteModule
	repairOrders *repairOrderModule
	garages      *tenantRepo.PostgresGarageRepository
	accessReader *tenantRepo.PostgresAccessReader
	customers    *customerUsecase.CustomerUseCase
	customerRepo *customerRepository.PostgresCustomerRepository
	vehicles     *customerUsecase.VehicleUseCase
	catalogue    *catalogueUsecase.UseCase
	files        *fileUsecase.UseCase
	licenses     middleware.LicenseChecker
	notification *notificationUsecase.NotificationUseCase
	otps         identityUsecase.OTPStore
	redis        redis.UniversalClient
	events       *outbox.EventPublisher
	audit        *audit.Logger
	tx           garageTransactor
	signingKey   []byte
}

func buildBooking(d bookingDeps) *bookingModule {
	manageKey, hashRoot := bookingKeys(d.signingKey)
	contactKey := deriveKey(hashRoot, "vietgara/booking-contact/v1")

	uc := bookingUsecase.New(bookingUsecase.Deps{
		Repo:      d.repo,
		Garages:   bookingGarages{garages: d.garages},
		Customers: bookingCustomers{customers: d.customers, vehicles: d.vehicles, repo: d.customerRepo},
		Jobs:      bookingJobs{jobs: d.catalogue},
		Audit:     d.audit,
		Events:    d.events,
		Photos:    bookingPhotos{files: d.files},
		Owners:    d.accessReader,
		// The technician of a booking is any active member of the staff (R2).
		Technicians: bookingTechnicians{access: d.accessReader},
		Documents:   bookingDocuments{quotes: d.quotes.uc, orders: d.repairOrders.uc, jobs: d.catalogue},
		Visits:      bookingVisits{quotes: d.quotes.quotes, orders: d.repairOrders.repo},
		ManageKey:   manageKey, ContactKey: contactKey,
	})

	var bursts bookingUsecase.Bursts = bookingRepository.NewMemoryBursts(nil)
	if d.redis != nil {
		bursts = bookingRepository.NewRedisBursts(d.redis)
	}

	public := bookingUsecase.NewPublic(bookingUsecase.PublicDeps{
		UseCase:  uc,
		Tx:       d.tx,
		Pages:    bookingPages{garages: d.garages, licenses: d.licenses, files: d.files},
		Resolver: bookingResolver{customers: d.customers, vehicles: d.vehicles},
		OTPs:     bookingOTPs{store: d.otps},
		Mailer:   bookingMailer{uc: d.notification},
		Captcha:  turnstile.New(envOr("TURNSTILE_SECRET_KEY", ""), envOr("TURNSTILE_VERIFY_URL", "")),
		Bursts:   bursts, OTPSecret: deriveKey(d.signingKey, "vietgara/booking-otp/v1"),
		// The same plate rules as the vehicle made at verification.
		NormalizePlate: bookingPlate,
		// The wait before a new code (30 seconds); the blackbox stack shortens it.
		ResendCooldown: envDuration("BOOKING_CODE_RESEND_COOLDOWN", bookingDomain.OTPResendCooldown),
		ContactKey:     contactKey,
		IPKey:          deriveKey(hashRoot, "vietgara/booking-ip/v1"),
	})

	reminder := bookingUsecase.NewReminderJob(bookingUsecase.ReminderDeps{
		UseCase: uc, Tx: d.tx, Mailer: bookingReminders{uc: d.notification},
	})

	return &bookingModule{
		uc: uc, public: public, reminder: reminder, settings: bookingHandler.NewSettingsServer(uc), server: bookingHandler.NewServer(uc), bays: bookingHandler.NewBayServer(uc),
		pages: bookingHandler.NewPublicServer(public), owner: bookingHandler.NewOwnerServer(public),
	}
}

// bookingKeys returns the key that signs the manage tokens, which must keep
// working for as long as the e-mails that carry them are kept, and the root the
// hashes of the contacts and addresses derive from, which the limits and the
// no-show history are counted by. Both come from their own secret
// (BOOKING_MANAGE_KEY), not from the JWT signing key, so rotating that key
// neither breaks the links nor resets the counters. Rotating BOOKING_MANAGE_KEY
// does both. Without it, or when it is too short, they derive from the signing
// key, as the opt-out key does, and a warning says so.
func bookingKeys(signingKey []byte) (manage, hashRoot []byte) {
	key := envOr("BOOKING_MANAGE_KEY", "")
	if len(key) >= minSigningKeyLen {
		return []byte(key), []byte(key)
	}

	if key != "" {
		slog.Warn("BOOKING_MANAGE_KEY is too short and is ignored: manage links and booking contact hashes follow JWT_SIGNING_KEY", "min_length", minSigningKeyLen)
	} else {
		slog.Warn("BOOKING_MANAGE_KEY is not set: manage links and booking contact hashes follow JWT_SIGNING_KEY, and rotating it breaks the links and resets the counters")
	}

	return deriveKey(signingKey, "vietgara/booking-manage/v1"), signingKey
}

// bookingPlate is the Customer module's plate normalizer, so that a plate the
// booking page accepts is accepted again when verification makes the vehicle; its
// refusals are the booking's field errors.
func bookingPlate(plate string) (string, error) {
	normalized, err := customerDomain.NormalizeLicensePlate(plate)

	switch {
	case errors.Is(err, customerDomain.ErrLicensePlateRequired):
		return "", &bookingDomain.FieldError{Field: "vehiclePlate", Issue: apperror.IssueRequired, Message: "vehiclePlate is required"}
	case errors.Is(err, customerDomain.ErrInvalidLicensePlate):
		return "", &bookingDomain.FieldError{Field: "vehiclePlate", Issue: apperror.IssueInvalid, Message: "vehiclePlate is 4 to 12 letters or digits"}
	}

	return normalized, err
}

// bookingGarages gives Booking the garage's time zone.
type bookingGarages struct {
	garages *tenantRepo.PostgresGarageRepository
}

func (a bookingGarages) Timezone(ctx context.Context, garageID string) (string, error) {
	garage, err := a.garages.FindByID(ctx, garageID)
	if err != nil {
		return "", err
	}

	return garage.Timezone, nil
}

// bookingJobs gives Booking the job catalogue: a booking names active jobs.
type bookingJobs struct {
	jobs *catalogueUsecase.UseCase
}

func (a bookingJobs) CheckActive(ctx context.Context, garageID string, ids []string) error {
	for _, id := range ids {
		job, err := a.jobs.GetJob(ctx, garageID, id)
		if appErr, ok := apperror.As(err); ok && appErr.Code == apperror.CodeNotFound {
			return bookingDomain.ErrJobNotFound
		}

		if err != nil {
			return err
		}

		if !job.IsActive {
			return bookingDomain.ErrJobInactive
		}
	}

	return nil
}

// maxBookableJobs bounds how many jobs the public page lists.
const maxBookableJobs = 500

// Active lists the garage's active jobs, by category and name.
func (a bookingJobs) Active(ctx context.Context, garageID string) ([]bookingUsecase.JobView, error) {
	var out []bookingUsecase.JobView

	for page := 1; len(out) < maxBookableJobs; page++ {
		res, err := a.jobs.ListJobs(ctx, catalogueUsecase.ListJobsRequest{
			Page: page, PageSize: catalogueUsecase.MaxPageSize, GarageID: garageID,
		})
		if err != nil {
			return nil, err
		}

		for _, j := range res.Items {
			out = append(out, jobView(j))
		}

		if len(res.Items) == 0 || page*res.PageSize >= res.Total {
			break
		}
	}

	return out, nil
}

// Named returns the jobs with the ids, in the order asked; one that is gone is
// left out.
func (a bookingJobs) Named(ctx context.Context, garageID string, ids []string) ([]bookingUsecase.JobView, error) {
	out := make([]bookingUsecase.JobView, 0, len(ids))

	for _, id := range ids {
		job, err := a.jobs.GetJob(ctx, garageID, id)
		if isNotFound(err) {
			continue
		}

		if err != nil {
			return nil, err
		}

		out = append(out, jobView(job))
	}

	return out, nil
}

// Needs returns the duration and bay type of the garage's jobs among ids, in one
// read.
func (a bookingJobs) Needs(ctx context.Context, garageID string, ids []string) ([]bookingUsecase.JobNeedView, error) {
	needs, err := a.jobs.JobNeeds(ctx, garageID, ids)
	if err != nil {
		return nil, err
	}

	out := make([]bookingUsecase.JobNeedView, len(needs))
	for i, n := range needs {
		out[i] = bookingUsecase.JobNeedView{ID: n.ID, DurationMinutes: n.DurationMinutes, BayType: n.BayType}
	}

	return out, nil
}

func jobView(j *catalogueDomain.Job) bookingUsecase.JobView {
	return bookingUsecase.JobView{
		ID: j.ID, Name: j.Name, Category: j.Category, DurationMinutes: j.DurationMinutes, BayType: j.BayType, LaborPrice: j.LaborPrice,
	}
}

// bookingTechnicians says who can be the technician of a booking: the owner, or an
// active member of the garage's staff, the people a repair-order line can be
// assigned to (R2).
type bookingTechnicians struct {
	access *tenantRepo.PostgresAccessReader
}

func (a bookingTechnicians) Active(ctx context.Context, garageID, userID string) (bool, error) {
	_, err := a.access.GarageAccess(ctx, garageID, userID)
	if errors.Is(err, access.ErrNoMembership) {
		return false, nil
	}

	return err == nil, err
}

// bookingCustomers gives Booking the customers and vehicles of the garage, and
// creates the walk-in customer of a manual booking (FR-CUS-01).
type bookingCustomers struct {
	customers *customerUsecase.CustomerUseCase
	vehicles  *customerUsecase.VehicleUseCase
	repo      *customerRepository.PostgresCustomerRepository
}

func (a bookingCustomers) InactiveIDs(ctx context.Context, garageID string, ids []string) (map[string]bool, error) {
	inactive, err := a.repo.InactiveIDs(ctx, garageID, ids)
	if err != nil {
		return nil, err
	}

	out := make(map[string]bool, len(inactive))
	for _, id := range inactive {
		out[id] = true
	}

	return out, nil
}

func (a bookingCustomers) Customer(ctx context.Context, garageID, customerID string) (bookingUsecase.CustomerView, error) {
	c, err := a.customers.Get(ctx, garageID, customerID)
	if isNotFound(err) {
		return bookingUsecase.CustomerView{}, bookingDomain.ErrCustomerNotFound
	}

	if err != nil {
		return bookingUsecase.CustomerView{}, err
	}

	return customerView(c), nil
}

func (a bookingCustomers) Vehicle(ctx context.Context, garageID, vehicleID string) (bookingUsecase.VehicleView, error) {
	v, err := a.vehicles.Get(ctx, garageID, vehicleID)
	if isNotFound(err) {
		return bookingUsecase.VehicleView{}, bookingDomain.ErrVehicleNotFound
	}

	if err != nil {
		return bookingUsecase.VehicleView{}, err
	}

	return bookingUsecase.VehicleView{ID: v.ID, CustomerID: v.CustomerID, Plate: v.LicensePlate, Active: v.IsActive}, nil
}

func (a bookingCustomers) CreateWalkIn(ctx context.Context, garageID, actorID string, c bookingUsecase.Contact) (bookingUsecase.CustomerView, error) {
	req := customerUsecase.CreateCustomerRequest{GarageID: garageID, ActorID: actorID, FullName: c.Name}

	if c.Phone != "" {
		req.Phone = &c.Phone
	}

	if c.Email != "" {
		req.Email = &c.Email
	}

	created, err := a.customers.Create(ctx, req)
	if err != nil {
		return bookingUsecase.CustomerView{}, err
	}

	return customerView(created), nil
}

// VehicleByPlate finds the customer's vehicle by its plate, ignoring
// separators and case, and creates it when the customer has none.
func (a bookingCustomers) VehicleByPlate(
	ctx context.Context, garageID, actorID, customerID, plate string,
) (bookingUsecase.VehicleView, error) {
	key := customerDomain.LicensePlateKey(plate)

	for page := 1; ; page++ {
		res, err := a.vehicles.List(ctx, customerUsecase.ListVehiclesRequest{
			Page: page, PageSize: customerUsecase.MaxPageSize,
			GarageID: garageID, CustomerID: customerID, IncludeInactive: true,
		})
		if err != nil {
			return bookingUsecase.VehicleView{}, err
		}

		for _, v := range res.Items {
			if customerDomain.LicensePlateKey(v.LicensePlate) != key {
				continue
			}

			if !v.IsActive {
				return bookingUsecase.VehicleView{}, bookingDomain.ErrVehicleInactive
			}

			return bookingUsecase.VehicleView{ID: v.ID, CustomerID: v.CustomerID, Plate: v.LicensePlate, Active: true}, nil
		}

		if len(res.Items) == 0 || page*res.PageSize >= res.Total {
			break
		}
	}

	v, err := a.vehicles.Create(ctx, customerUsecase.CreateVehicleRequest{
		GarageID: garageID, ActorID: actorID, CustomerID: customerID, LicensePlate: strings.TrimSpace(plate),
	})
	if err != nil {
		return bookingUsecase.VehicleView{}, err
	}

	return bookingUsecase.VehicleView{ID: v.ID, CustomerID: v.CustomerID, Plate: v.LicensePlate, Active: true}, nil
}

func customerView(c *customerDomain.Customer) bookingUsecase.CustomerView {
	return bookingUsecase.CustomerView{ID: c.ID, Name: c.FullName, Email: c.Email, Phone: c.Phone, Locale: c.Locale, Active: c.IsActive}
}

func isNotFound(err error) bool {
	var appErr *apperror.AppError

	return errors.As(err, &appErr) && appErr.Code == apperror.CodeNotFound
}

// bookingPages gives the public page what it says of a garage, and whether the
// garage takes bookings now: active, licence not locked, plan with the feature
// booking (D1, D36). It runs in the garage's transaction.
type bookingPages struct {
	garages  *tenantRepo.PostgresGarageRepository
	licenses middleware.LicenseChecker
	files    *fileUsecase.UseCase
}

func (a bookingPages) Page(ctx context.Context, garageID string) (bookingUsecase.PageGarage, error) {
	garage, err := a.garages.FindByID(ctx, garageID)
	if errors.Is(err, tenantDomain.ErrGarageNotFound) {
		return bookingUsecase.PageGarage{}, nil
	}

	if err != nil {
		return bookingUsecase.PageGarage{}, err
	}

	l, err := a.licenses.License(ctx, garageID)
	if err != nil {
		return bookingUsecase.PageGarage{}, err
	}

	page := bookingUsecase.PageGarage{
		Name: garage.Name, Address: deref(garage.Address), Phone: deref(garage.Phone), Timezone: garage.Timezone,
		Bookable: garage.Status == tenantDomain.GarageStatusActive && l.Mode != middleware.LicenseLocked && !l.Excludes(feature.Booking),
	}

	if garage.LogoKey != nil {
		page.LogoURL = a.files.PublicURL(*garage.LogoKey)
	}

	return page, nil
}

// bookingResolver finds or creates the walk-in customer and vehicle of a verified
// public booking (LLD 12.6).
type bookingResolver struct {
	customers *customerUsecase.CustomerUseCase
	vehicles  *customerUsecase.VehicleUseCase
}

func (a bookingResolver) Resolve(ctx context.Context, req bookingUsecase.ResolveRequest) (bookingUsecase.Resolved, error) {
	walkIn, err := a.customers.ResolveWalkIn(ctx, customerUsecase.WalkInRequest{
		GarageID: req.GarageID, FullName: req.Name, Email: req.Email, Phone: req.Phone, Locale: req.Locale,
	})
	if err != nil {
		return bookingUsecase.Resolved{}, err
	}

	out := bookingUsecase.Resolved{
		CustomerID: walkIn.Customer.ID, PhoneOwnerID: walkIn.PhoneOwnerID, Deactivated: !walkIn.Customer.IsActive,
	}

	// A deactivated customer is linked, not reactivated; a vehicle is created for
	// an active one only.
	if out.Deactivated {
		return out, nil
	}

	v, err := a.vehicles.ResolveByPlate(ctx, req.GarageID, walkIn.Customer.ID, req.Plate)
	if err != nil {
		return bookingUsecase.Resolved{}, err
	}

	if v != nil {
		out.VehicleID = v.ID
	}

	return out, nil
}

// bookingPhotos keeps the photos of a booking in the file registry.
type bookingPhotos struct {
	files *fileUsecase.UseCase
}

func (a bookingPhotos) Count(ctx context.Context, garageID, bookingID string) (int, error) {
	ids, err := a.files.BookingPhotoIDs(ctx, garageID, bookingID)

	return len(ids), err
}

func (a bookingPhotos) IDs(ctx context.Context, garageID, bookingID string) ([]string, error) {
	return a.files.BookingPhotoIDs(ctx, garageID, bookingID)
}

func (a bookingPhotos) Add(ctx context.Context, garageID, bookingID string, content []byte, contentType string) error {
	err := a.files.StoreBookingPhoto(ctx, garageID, bookingID, content, contentType)
	if appErr, ok := apperror.As(err); ok && appErr.Code == apperror.CodeInvalidArgument {
		return bookingDomain.ErrPhotoRejected
	}

	return err
}

func (a bookingPhotos) Delete(ctx context.Context, garageID string, bookingIDs []string) error {
	return a.files.DeleteBookingPhotos(ctx, garageID, bookingIDs)
}

// bookingOTPs keeps the verification codes in the store of the account codes
// (Redis, or memory without it), under their own keys.
type bookingOTPs struct {
	store identityUsecase.OTPStore
}

func (a bookingOTPs) Get(ctx context.Context, key string) (*bookingDomain.OTP, error) {
	otp, err := a.store.Get(ctx, key)
	if err != nil || otp == nil {
		return nil, err
	}

	return &bookingDomain.OTP{CodeHash: otp.CodeHash, ExpiresAt: otp.ExpiresAt, ResendAt: otp.ResendAt, Attempts: otp.Attempts}, nil
}

func (a bookingOTPs) Put(ctx context.Context, key string, otp *bookingDomain.OTP) error {
	return a.store.Put(ctx, key, &identityDomain.OTP{CodeHash: otp.CodeHash, ExpiresAt: otp.ExpiresAt, ResendAt: otp.ResendAt, Attempts: otp.Attempts})
}

func (a bookingOTPs) IncrementAttempts(ctx context.Context, key string) (int, error) {
	return a.store.IncrementAttempts(ctx, key)
}

func (a bookingOTPs) Delete(ctx context.Context, key string) error { return a.store.Delete(ctx, key) }

// bookingMailer e-mails the verification code through Notification.
type bookingMailer struct {
	uc *notificationUsecase.NotificationUseCase
}

func (a bookingMailer) Deliverable(ctx context.Context, email string) (bool, error) {
	return a.uc.BookingCodeDeliverable(ctx, email)
}

func (a bookingMailer) SendCode(ctx context.Context, m bookingUsecase.CodeMail) error {
	err := a.uc.SendBookingCode(ctx, notificationUsecase.BookingCodeRequest{
		GarageID: m.GarageID, BookingID: m.BookingID, Name: m.Name, Email: m.Email, Locale: m.Locale, Code: m.Code, Minutes: m.Minutes,
	})
	if errors.Is(err, notificationUsecase.ErrNotDelivered) {
		return &bookingDomain.FieldError{Field: "contact.email", Issue: "undeliverable", Message: "contact.email cannot receive e-mail"}
	}

	return err
}

// bookingNotices lets Notification read the booking an e-mail is about, with the
// link that manages it, without importing Booking.
type bookingNotices struct {
	uc *bookingUsecase.UseCase
}

func (a bookingNotices) Get(ctx context.Context, garageID, bookingID string) (notificationUsecase.BookingInfo, error) {
	n, err := a.uc.Notice(ctx, garageID, bookingID)
	if isNotFound(err) {
		return notificationUsecase.BookingInfo{}, notificationUsecase.ErrBookingNotFound
	}

	if err != nil {
		return notificationUsecase.BookingInfo{}, err
	}

	return notificationUsecase.BookingInfo{
		ID: n.BookingID, CustomerID: n.CustomerID, ContactName: n.ContactName, ContactEmail: n.ContactEmail, Locale: n.Locale,
		VehiclePlate: n.VehiclePlate, StartsAt: n.StartsAt, Timezone: n.Timezone, JobNames: n.JobNames, ManageToken: n.ManageToken,
	}, nil
}

// bookingDocuments creates the quote or repair order a booking converts to
// (FR-BKG-07), over the Quote and Repair Order use cases, in the caller's
// transaction. Each job becomes one labor line at its current labor price, then
// one line per suggested part at the part's current price, as the job picker of
// a quote does (FR-CAT-06); a suggested part marked non-billable is a hidden
// consumable (FR-CAT-08). A job the garage has deactivated since is still read: a
// booking keeps its jobs (D44), so converting it does not fail on that.
type bookingDocuments struct {
	quotes *quoteUsecase.QuoteUseCase
	orders *repairorderUsecase.RepairOrderUseCase
	jobs   *catalogueUsecase.UseCase
}

// errUnknownDocument is a conversion to a document the module does not make; the
// use case refuses the target first, so it is a mistake of the caller.
var errUnknownDocument = errors.New("convert booking: unknown document type")

// documentLine is a line of the new document, whichever kind it is.
type documentLine struct {
	part            bool
	partID          *string
	description     string
	quantity        string
	unitID          string
	enteredQuantity string
	unitPrice       int64
	jobID           string
	nonBillable     bool
}

func (a bookingDocuments) Create(ctx context.Context, req bookingUsecase.DocumentRequest) (string, error) {
	lines, err := a.lines(ctx, req.GarageID, req.JobIDs)
	if err != nil {
		return "", err
	}

	switch req.Type {
	case bookingDomain.DocumentQuote:
		inputs := make([]quoteUsecase.LineInput, len(lines))

		for i, l := range lines {
			itemType := quoteDomain.ItemTypeLabor
			if l.part {
				itemType = quoteDomain.ItemTypePart
			}

			inputs[i] = quoteUsecase.LineInput{
				ItemType: itemType, ItemRefID: l.partID, Description: l.description, Quantity: l.quantity, UnitID: l.unitID,
				EnteredQuantity: l.enteredQuantity, UnitPrice: l.unitPrice, JobID: &lines[i].jobID, NonBillable: l.nonBillable,
			}
		}

		q, err := a.quotes.Create(ctx, quoteUsecase.CreateQuoteRequest{
			GarageID: req.GarageID, ActorID: req.ActorID, CustomerID: req.CustomerID, VehicleID: req.VehicleID, Notes: req.Note, Lines: inputs,
		})
		if err != nil {
			return "", err
		}

		return q.ID, nil
	case bookingDomain.DocumentRepairOrder:
		inputs := make([]repairorderUsecase.LineInput, len(lines))

		for i, l := range lines {
			itemType := repairorderDomain.ItemTypeLabor
			if l.part {
				itemType = repairorderDomain.ItemTypePart
			}

			inputs[i] = repairorderUsecase.LineInput{
				ItemType: itemType, ItemRefID: l.partID, Description: l.description, Quantity: l.quantity, UnitID: l.unitID,
				EnteredQuantity: l.enteredQuantity, UnitPrice: l.unitPrice, JobID: &lines[i].jobID, NonBillable: l.nonBillable,
			}

			// The booking's technician does the work: every labor line is theirs (R5).
			if !l.part && req.TechnicianID != "" {
				inputs[i].AssignedTechnicianIDs = []string{req.TechnicianID}
			}
		}

		ro, err := a.orders.Create(ctx, repairorderUsecase.CreateRepairOrderRequest{
			GarageID: req.GarageID, ActorID: req.ActorID, VehicleID: req.VehicleID, Lines: inputs,
		})
		if err != nil {
			return "", err
		}

		return ro.ID, nil
	default:
		return "", fmt.Errorf("%w: %q", errUnknownDocument, req.Type)
	}
}

// lines expands the booking's jobs into document lines, in the order of the
// booking.
func (a bookingDocuments) lines(ctx context.Context, garageID string, jobIDs []string) ([]documentLine, error) {
	var out []documentLine

	for _, id := range jobIDs {
		job, err := a.jobs.GetJob(ctx, garageID, id)
		if isNotFound(err) {
			return nil, bookingDomain.ErrJobNotFound
		}

		if err != nil {
			return nil, err
		}

		out = append(out, documentLine{description: job.Name, quantity: "1", unitPrice: job.LaborPrice, jobID: job.ID})

		for _, p := range job.Parts {
			// A suggestion whose part was deactivated is left out, as the picker does.
			if !p.PartIsActive {
				continue
			}

			partID, line := p.PartID, documentLine{
				part: true, description: p.PartName, quantity: p.Quantity, unitPrice: p.BasePrice, jobID: job.ID, nonBillable: p.NonBillable,
			}
			line.partID = &partID

			if p.UnitID != nil {
				line.unitID, line.enteredQuantity = *p.UnitID, p.Quantity
			}

			out = append(out, line)
		}
	}

	return out, nil
}

// bookingVisits reads the progress of the documents of converted bookings
// (FR-BKG-11, LLD 12.9) over the Repair Order and Quote repositories.
type bookingVisits struct {
	quotes *quoteRepository.PostgresRepository
	orders *repairorderRepository.PostgresRepository
}

func (a bookingVisits) Visits(
	ctx context.Context, garageID string, docs []bookingUsecase.DocumentRef,
) (map[bookingUsecase.DocumentRef]bookingUsecase.Visit, error) {
	var quoteIDs, orderIDs []string

	for _, d := range docs {
		if d.Type == bookingDomain.DocumentQuote {
			quoteIDs = append(quoteIDs, d.ID)
		} else {
			orderIDs = append(orderIDs, d.ID)
		}
	}

	quoteStatus, err := a.quotes.Statuses(ctx, garageID, quoteIDs)
	if err != nil {
		return nil, err
	}

	// A quote that became a repair order is followed through it.
	var converted []string

	for id, status := range quoteStatus {
		if status == string(quoteDomain.StatusConverted) {
			converted = append(converted, id)
		}
	}

	orders, err := a.orders.Briefs(ctx, garageID, orderIDs)
	if err != nil {
		return nil, err
	}

	made, err := a.orders.BriefsOfQuotes(ctx, garageID, converted)
	if err != nil {
		return nil, err
	}

	out := make(map[bookingUsecase.DocumentRef]bookingUsecase.Visit, len(docs))

	for _, o := range orders {
		ref := bookingUsecase.DocumentRef{Type: bookingDomain.DocumentRepairOrder, ID: o.ID}
		out[ref] = bookingUsecase.Visit{Document: ref, Status: visitStatusOfOrder(o.Status)}
	}

	for _, o := range made {
		quote := bookingUsecase.DocumentRef{Type: bookingDomain.DocumentQuote, ID: o.QuoteID}
		order := bookingUsecase.DocumentRef{Type: bookingDomain.DocumentRepairOrder, ID: o.ID}
		out[quote] = bookingUsecase.Visit{Document: order, Status: visitStatusOfOrder(o.Status)}
	}

	for id, status := range quoteStatus {
		ref := bookingUsecase.DocumentRef{Type: bookingDomain.DocumentQuote, ID: id}
		if _, followed := out[ref]; !followed {
			out[ref] = bookingUsecase.Visit{Document: ref, Status: status}
		}
	}

	return out, nil
}

// SourceQuote returns the quote a repair order was made from.
func (a bookingVisits) SourceQuote(ctx context.Context, garageID, repairOrderID string) (string, error) {
	orders, err := a.orders.Briefs(ctx, garageID, []string{repairOrderID})
	if err != nil || len(orders) == 0 {
		return "", err
	}

	return orders[0].QuoteID, nil
}

// visitStatusOfOrder maps a repair order's status to the visit's: waiting (open,
// waiting_on_parts), in_service, done (completed, closed) or cancelled.
func visitStatusOfOrder(status string) string {
	switch repairorderDomain.RepairOrderStatus(status) {
	case repairorderDomain.StatusInProgress:
		return "in_service"
	case repairorderDomain.StatusCompleted, repairorderDomain.StatusClosed:
		return "done"
	case repairorderDomain.StatusCancelled:
		return "cancelled"
	case repairorderDomain.StatusOpen, repairorderDomain.StatusWaitingOnParts:
	}

	return "waiting"
}

// bookingReminders e-mails the reminder of a booking through Notification.
type bookingReminders struct {
	uc *notificationUsecase.NotificationUseCase
}

func (a bookingReminders) SendReminder(ctx context.Context, garageID, bookingID string) (bool, error) {
	return a.uc.BookingReminder(ctx, garageID, bookingID)
}
