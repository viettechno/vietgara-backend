//go:build integration

package repository_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/internal/booking/repository"
	"github.com/viettechno/vietgara-backend/internal/booking/usecase"
	customerDomain "github.com/viettechno/vietgara-backend/internal/customer/domain"
	customerRepository "github.com/viettechno/vietgara-backend/internal/customer/repository"
	customerUsecase "github.com/viettechno/vietgara-backend/internal/customer/usecase"
	"github.com/viettechno/vietgara-backend/internal/mocks"
	platformdb "github.com/viettechno/vietgara-backend/internal/platform/db"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

// inDays is a time within the next days, at 10:00 in Ho Chi Minh City.
func inDays(days int) time.Time {
	hcm := time.FixedZone("ICT", 7*3600)
	day := time.Now().In(hcm).AddDate(0, 0, days)

	return time.Date(day.Year(), day.Month(), day.Day(), 10, 0, 0, 0, hcm)
}

func contactOf(email string) []byte { return domain.ContactHash([]byte("contact-key"), email) }

func TestDefinerFunctionsSeeWhatAPublicCallCannot(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	ctx := t.Context()

	// Booking is on at garage A only.
	w.in(t, w.garageA, func(ctx context.Context) {
		s := domain.DefaultSettings(w.garageA)
		s.Enabled, s.Slug = true, "qa-gara-a"
		require.NoError(t, w.repo.SaveSettings(ctx, s))
	})
	w.in(t, w.garageB, func(ctx context.Context) {
		s := domain.DefaultSettings(w.garageB)
		s.Enabled, s.Slug = false, "qa-gara-b"
		require.NoError(t, w.repo.SaveSettings(ctx, s))
	})

	// A public call has no tenant: no scope at all, as the pool sees it.
	id, err := w.repo.FindGarageBySlug(ctx, "QA-Gara-A")
	require.NoError(t, err)
	assert.Equal(t, w.garageA, id, "the slug is compared without case")

	_, err = w.repo.FindGarageBySlug(ctx, "qa-gara-b")
	require.ErrorIs(t, err, domain.ErrPageNotFound, "a garage that switched booking off is an unknown slug")

	_, err = w.repo.FindGarageBySlug(ctx, "nobody")
	require.ErrorIs(t, err, domain.ErrPageNotFound)

	// Without the definer function the table is closed to a call with no tenant.
	var direct int

	require.NoError(t, platformdb.QuerierFromContext(ctx, w.pool).QueryRow(ctx, `SELECT count(*) FROM booking_settings`).Scan(&direct))
	assert.Zero(t, direct, "row-level security hides the settings from a call with no garage")

	booking := w.newBooking(t, w.garageA, domain.StatusConfirmed, inDays(3))
	w.save(t, booking)

	got, err := w.repo.FindGarageOfBooking(ctx, booking.ID)
	require.NoError(t, err)
	assert.Equal(t, w.garageA, got)

	_, err = w.repo.FindGarageOfBooking(ctx, uuid.NewString())
	require.ErrorIs(t, err, domain.ErrBookingNotFound)
}

func TestCountingOpenBookingsOfAContactAcrossGarages(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	ctx := t.Context()
	mine, other := contactOf("visitor@example.test"), contactOf("other@example.test")
	now := time.Now()

	add := func(garage string, status domain.Status, starts time.Time, contact []byte) *domain.Booking {
		b := w.newBooking(t, garage, status, starts)
		b.ContactHash = contact
		w.save(t, b)

		return b
	}

	open1 := add(w.garageA, domain.StatusRequested, inDays(2), mine)
	add(w.garageA, domain.StatusConfirmed, inDays(3), mine)
	add(w.garageB, domain.StatusConfirmed, inDays(4), mine)
	add(w.garageA, domain.StatusCancelled, inDays(5), mine)
	add(w.garageA, domain.StatusNoShow, inDays(5), mine)
	add(w.garageA, domain.StatusArrived, inDays(5), mine)
	add(w.garageA, domain.StatusConfirmed, now.Add(-48*time.Hour), mine) // in the past
	add(w.garageA, domain.StatusConfirmed, inDays(6), other)

	pending := w.newBooking(t, w.garageA, domain.StatusPendingVerification, inDays(7))
	pending.ContactHash, pending.CustomerID, pending.VehicleID = mine, nil, nil
	hold := now.Add(15 * time.Minute)
	pending.HoldExpiresAt = &hold
	w.save(t, pending)

	n, err := w.repo.CountOpenPlatform(ctx, mine, "", now)
	require.NoError(t, err)
	assert.Equal(t, 3, n, "requested or confirmed, in the future, in every garage; no held, cancelled, arrived or past booking")

	n, err = w.repo.CountOpenPlatform(ctx, mine, open1.ID, now)
	require.NoError(t, err)
	assert.Equal(t, 2, n, "the booking being verified is left out of its own count")

	n, err = w.repo.CountOpenPlatform(ctx, contactOf("nobody@example.test"), "", now)
	require.NoError(t, err)
	assert.Zero(t, n)

	w.in(t, w.garageA, func(ctx context.Context) {
		n, err := w.repo.CountOpen(ctx, w.garageA, mine, "", now)
		require.NoError(t, err)
		assert.Equal(t, 2, n, "at the garage only")

		n, err = w.repo.CountOpen(ctx, w.garageA, mine, open1.ID, now)
		require.NoError(t, err)
		assert.Equal(t, 1, n)

		n, err = w.repo.CountNoShows(ctx, w.garageA, mine)
		require.NoError(t, err)
		assert.Equal(t, 1, n, "the no-show count is read from the bookings (D4)")

		ids, err := w.repo.BookingIDsOfCustomer(ctx, w.garageA, w.customer)
		require.NoError(t, err)
		assert.Len(t, ids, 7, "every booking of the customer, the garage's own")
	})

	w.in(t, w.garageB, func(ctx context.Context) {
		n, err := w.repo.CountOpen(ctx, w.garageB, mine, "", now)
		require.NoError(t, err)
		assert.Equal(t, 1, n, "garage B sees its own bookings only")
	})
}

func TestUnverifiedBookingsAreDeletedAnHourAfterTheirHold(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	now := time.Now()

	unverified := func(garage string, holdEnded time.Duration) *domain.Booking {
		b := w.newBooking(t, garage, domain.StatusPendingVerification, inDays(3))
		b.CustomerID, b.VehicleID = nil, nil
		ended := now.Add(-holdEnded)
		b.HoldExpiresAt = &ended
		w.save(t, b)

		return b
	}

	old, older := unverified(w.garageA, 90*time.Minute), unverified(w.garageB, 3*time.Hour)
	recent := unverified(w.garageA, 30*time.Minute)
	live := unverified(w.garageA, -10*time.Minute) // the hold has not ended
	verified := w.newBooking(t, w.garageA, domain.StatusRequested, inDays(2))
	w.save(t, verified)

	n, err := w.repo.DeleteExpiredUnverified(t.Context(), now.Add(-time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 2, n, "across garages, with no tenant in scope")

	left := func(garage, id string) bool {
		var ok bool

		w.in(t, garage, func(ctx context.Context) {
			_, err := w.repo.FindBooking(ctx, garage, id, false)
			ok = err == nil
		})

		return ok
	}

	assert.False(t, left(w.garageA, old.ID))
	assert.False(t, left(w.garageB, older.ID))
	assert.True(t, left(w.garageA, recent.ID), "still inside the hour after the hold")
	assert.True(t, left(w.garageA, live.ID))
	assert.True(t, left(w.garageA, verified.ID), "a verified booking is never deleted")

	var locked bool

	require.NoError(t, w.tx.WithTransaction(t.Context(), platformdb.Scope{}, func(ctx context.Context) error {
		got, err := w.repo.TryLockJob(ctx, "purge-unverified")
		require.NoError(t, err)
		assert.True(t, got)

		// A second session cannot take it while the first holds it.
		return w.tx.WithTransaction(platformdb.Detached(ctx), platformdb.Scope{}, func(ctx context.Context) error {
			locked, err = w.repo.TryLockJob(ctx, "purge-unverified")

			return err
		})
	}))
	assert.False(t, locked, "an advisory lock like the other jobs")
}

func TestTheOwnerPage(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	otherOwner := uuid.NewString()

	_, err := w.pg.Admin.ExecContext(t.Context(), `INSERT INTO users (id, email, full_name) VALUES ($1, 'other@x.test', 'Other')`, otherOwner)
	require.NoError(t, err)

	asUser := func(user string, fn func(ctx context.Context)) {
		t.Helper()

		require.NoError(t, w.tx.WithTransaction(t.Context(), platformdb.Scope{UserID: user}, func(ctx context.Context) error {
			fn(ctx)

			return nil
		}))
	}

	asUser(w.owner, func(ctx context.Context) {
		slug, err := w.repo.GetOwnerPage(ctx, w.owner)
		require.NoError(t, err)
		assert.Empty(t, slug)

		require.NoError(t, w.repo.SaveOwnerPage(ctx, w.owner, "owner1-qa"))
		require.NoError(t, w.repo.SaveOwnerPage(ctx, w.owner, "owner1-chain"), "the owner changes it")

		slug, err = w.repo.GetOwnerPage(ctx, w.owner)
		require.NoError(t, err)
		assert.Equal(t, "owner1-chain", slug)
	})

	err = w.tx.WithTransaction(t.Context(), platformdb.Scope{UserID: otherOwner}, func(ctx context.Context) error {
		return w.repo.SaveOwnerPage(ctx, otherOwner, "owner1-chain")
	})
	require.ErrorIs(t, err, domain.ErrOwnerSlugTaken, "a slug of another owner: %v", err)

	require.NoError(t, w.tx.WithTransaction(t.Context(), platformdb.Scope{UserID: otherOwner}, func(ctx context.Context) error {
		slug, err := w.repo.GetOwnerPage(ctx, w.owner)
		require.NoError(t, err)
		assert.Empty(t, slug, "row-level security: another user's page is not readable")

		return nil
	}))

	// A slug is also refused by the database when malformed.
	_, err = w.pg.Admin.ExecContext(t.Context(), `INSERT INTO booking_owner_pages (owner_user_id, slug) VALUES ($1, 'Bad Slug')`, otherOwner)
	require.Error(t, err)

	// The public lookup lists the owner's garages with booking on, by name.
	w.in(t, w.garageA, func(ctx context.Context) {
		s := domain.DefaultSettings(w.garageA)
		s.Enabled, s.Slug = true, "qa-gara-a"
		require.NoError(t, w.repo.SaveSettings(ctx, s))
	})
	w.in(t, w.garageB, func(ctx context.Context) {
		s := domain.DefaultSettings(w.garageB)
		s.Enabled, s.Slug = false, "qa-gara-b"
		require.NoError(t, w.repo.SaveSettings(ctx, s))
	})

	ids, err := w.repo.FindOwnerGarages(t.Context(), "OWNER1-CHAIN")
	require.NoError(t, err)
	assert.Equal(t, []string{w.garageA}, ids)

	ids, err = w.repo.FindOwnerGarages(t.Context(), "no-such-page")
	require.NoError(t, err)
	assert.Empty(t, ids)

	asUser(w.owner, func(ctx context.Context) { require.NoError(t, w.repo.SaveOwnerPage(ctx, w.owner, "")) })

	ids, err = w.repo.FindOwnerGarages(t.Context(), "owner1-chain")
	require.NoError(t, err)
	assert.Empty(t, ids, "an empty slug removed the page")
}

// ---- The public flow, end to end over the real repositories ----

type noUsage struct{}

func (noUsage) CustomerInUse(context.Context, string, string, []string) (bool, error) {
	return false, nil
}
func (noUsage) VehicleInUse(context.Context, string, string) (bool, error) { return false, nil }
func (noUsage) VehiclesInUse(context.Context, string, []string) (map[string]bool, error) {
	return map[string]bool{}, nil
}

// realTx gives the public use case its transactions.
type realTx struct{ tx *platformdb.TxManager }

func (r realTx) InGarage(ctx context.Context, garage string, fn func(context.Context) error) error {
	return r.tx.WithTransaction(ctx, platformdb.GarageScope(garage), fn)
}

func (r realTx) Run(ctx context.Context, fn func(context.Context) error) error {
	return r.tx.WithTransaction(ctx, platformdb.Scope{}, fn)
}

type openPages struct{}

func (openPages) Page(context.Context, string) (usecase.PageGarage, error) {
	return usecase.PageGarage{Name: "Gara", Timezone: "Asia/Ho_Chi_Minh", Bookable: true}, nil
}

// resolver is the customer matching of cmd/server over the real customer module.
type resolver struct {
	customers *customerUsecase.CustomerUseCase
	vehicles  *customerUsecase.VehicleUseCase
}

func (r resolver) Resolve(ctx context.Context, req usecase.ResolveRequest) (usecase.Resolved, error) {
	walkIn, err := r.customers.ResolveWalkIn(ctx, customerUsecase.WalkInRequest{
		GarageID: req.GarageID, FullName: req.Name, Email: req.Email, Phone: req.Phone, Locale: req.Locale,
	})
	if err != nil {
		return usecase.Resolved{}, err
	}

	out := usecase.Resolved{CustomerID: walkIn.Customer.ID, PhoneOwnerID: walkIn.PhoneOwnerID, Deactivated: !walkIn.Customer.IsActive}

	if out.Deactivated {
		return out, nil
	}

	v, err := r.vehicles.ResolveByPlate(ctx, req.GarageID, walkIn.Customer.ID, req.Plate)
	if err != nil {
		return usecase.Resolved{}, err
	}

	if v != nil {
		out.VehicleID = v.ID
	}

	return out, nil
}

// codeBox keeps the codes that were mailed, and the store they are checked in.
type codeBox struct {
	mu    sync.Mutex
	codes map[string]string
	otps  map[string]*domain.OTP
}

func newCodeBox() *codeBox {
	return &codeBox{codes: map[string]string{}, otps: map[string]*domain.OTP{}}
}

func (c *codeBox) Deliverable(context.Context, string) (bool, error) { return true, nil }

func (c *codeBox) SendCode(_ context.Context, m usecase.CodeMail) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.codes[m.BookingID] = m.Code

	return nil
}

func (c *codeBox) Get(_ context.Context, key string) (*domain.OTP, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.otps[key], nil
}

func (c *codeBox) Put(_ context.Context, key string, otp *domain.OTP) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.otps[key] = otp

	return nil
}

func (c *codeBox) IncrementAttempts(_ context.Context, key string) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.otps[key].Attempts++

	return c.otps[key].Attempts, nil
}

func (c *codeBox) Delete(_ context.Context, key string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	delete(c.otps, key)

	return nil
}

func (c *codeBox) codeOf(bookingID string) string {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.codes[bookingID]
}

type publicWorld struct {
	*world
	public    *usecase.PublicUseCase
	customers *customerUsecase.CustomerUseCase
	vehicles  *customerUsecase.VehicleUseCase
	codes     *codeBox
}

func newPublicWorld(t *testing.T) *publicWorld {
	t.Helper()

	w := newWorld(t)

	customerRepo := customerRepository.NewPostgresCustomerRepository(w.pool)
	vehicleRepo := customerRepository.NewPostgresVehicleRepository(w.pool)
	customers := customerUsecase.NewCustomerUseCase(customerRepo, vehicleRepo, noUsage{})
	vehicles := customerUsecase.NewVehicleUseCase(vehicleRepo, customerRepo, nil, noUsage{})

	garages := mocks.NewMockBookingGarageReader(t)
	garages.EXPECT().Timezone(mock.Anything, mock.Anything).Return("Asia/Ho_Chi_Minh", nil).Maybe()

	audit := mocks.NewMockBookingAuditLogger(t)
	audit.EXPECT().Record(mock.Anything, mock.Anything).Return(nil).Maybe()

	photos := mocks.NewMockBookingPhotos(t)
	photos.EXPECT().Count(mock.Anything, mock.Anything, mock.Anything).Return(0, nil).Maybe()

	staff := usecase.New(usecase.Deps{
		Repo: w.repo, Garages: garages, Audit: audit, Jobs: fakeJobs{}, Events: fakeEvents{}, Photos: photos,
		Customers: fakeCustomers{customer: usecase.CustomerView{ID: w.customer, Name: "An", Active: true}},
		ManageKey: []byte("0123456789abcdef0123456789abcdef"),
	})

	codes := newCodeBox()

	captcha := mocks.NewMockBookingCaptcha(t)
	captcha.EXPECT().Enabled().Return(false).Maybe()

	public := usecase.NewPublic(usecase.PublicDeps{
		UseCase: staff, Tx: realTx{tx: w.tx}, Pages: openPages{}, Resolver: resolver{customers: customers, vehicles: vehicles},
		OTPs: codes, Mailer: codes, Captcha: captcha, Bursts: repository.NewMemoryBursts(nil),
		OTPSecret: []byte("otp-secret"), ContactKey: []byte("contact-key"), IPKey: []byte("ip-key"),
		NormalizePlate: customerDomain.NormalizeLicensePlate,
	})

	pw := &publicWorld{world: w, public: public, customers: customers, vehicles: vehicles, codes: codes}

	// Booking is on at garage A: every day 08:00 to 12:00, slots of an hour for 5.
	hours := domain.WorkingHours{}
	for _, d := range []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday, time.Sunday} {
		hours[d] = []domain.TimeRange{{Start: 480, End: 720}}
	}

	s := domain.DefaultSettings(w.garageA)
	s.Enabled, s.Slug, s.WorkingHours, s.CapacityPerSlot, s.MinLeadMinutes = true, "qa-gara", hours, 5, 0

	w.in(t, w.garageA, func(ctx context.Context) { require.NoError(t, w.repo.SaveSettings(ctx, s)) })

	return pw
}

func (p *publicWorld) create(t *testing.T, email, plate string, starts time.Time) (*usecase.CreateResult, error) {
	t.Helper()

	return p.public.Create(t.Context(), usecase.PublicCreateRequest{
		Slug: "qa-gara", Contact: usecase.Contact{Name: "QA Visitor", Email: email, Phone: "0933000013"}, VehiclePlate: plate,
		JobIDs: []string{uuid.NewString()}, StartsAt: starts, Description: "noise",
	})
}

// TestThePublicFlowEndToEnd walks a visitor through the real tables: a held
// slot, the code, a walk-in customer and vehicle, a requested booking.
func TestThePublicFlowEndToEnd(t *testing.T) {
	t.Parallel()

	p := newPublicWorld(t)

	created, err := p.create(t, "Visitor@Example.TEST", "29b-130.13", inDays(2))
	require.NoError(t, err)

	// The slot list for the day shows the held place as taken: capacity 5 with one hold.
	slots, err := p.public.ListSlots(t.Context(), "qa-gara", inDays(2).Format("2006-01-02"), inDays(3).Format("2006-01-02"), nil)
	require.NoError(t, err)
	assert.Len(t, slots.Starts, 4, "08:00, 09:00, 10:00 and 11:00 all still have places: no counts leak")

	wrong, err := p.public.Verify(t.Context(), created.BookingID, "000000")
	require.Nil(t, wrong)
	require.Error(t, err)

	got, err := p.public.Verify(t.Context(), created.BookingID, p.codes.codeOf(created.BookingID))
	require.NoError(t, err)
	assert.Equal(t, domain.StatusRequested, got.Status)
	assert.NotEmpty(t, got.ManageToken)

	var customerID string

	p.in(t, p.garageA, func(ctx context.Context) {
		b, err := p.repo.FindBooking(ctx, p.garageA, created.BookingID, false)
		require.NoError(t, err)
		require.NotNil(t, b.CustomerID)

		var vehicles int

		require.NoError(t, p.pg.Admin.QueryRowContext(t.Context(), `SELECT count(*) FROM vehicles WHERE garage_id = $1 AND license_plate_key = '29B13013'`, p.garageA).Scan(&vehicles))
		require.Equal(t, 1, vehicles, "the vehicle was created")
		require.NotNil(t, b.VehicleID)
		assert.Nil(t, b.HoldExpiresAt)
		assert.Equal(t, "29B-130.13", b.VehiclePlate)

		customerID = *b.CustomerID

		c, err := p.customers.Get(ctx, p.garageA, customerID)
		require.NoError(t, err)
		assert.Equal(t, "visitor@example.test", *c.Email)
		assert.Equal(t, "+84933000013", *c.Phone)
		assert.Nil(t, c.CreatedBy)
	})

	// A second booking by the same e-mail reuses the customer and finds the vehicle.
	second, err := p.create(t, "visitor@example.test", "29B 130 13", inDays(3))
	require.NoError(t, err)

	_, err = p.public.Verify(t.Context(), second.BookingID, p.codes.codeOf(second.BookingID))
	require.NoError(t, err)

	p.in(t, p.garageA, func(ctx context.Context) {
		b, err := p.repo.FindBooking(ctx, p.garageA, second.BookingID, false)
		require.NoError(t, err)
		assert.Equal(t, customerID, *b.CustomerID, "the verified e-mail finds the customer")

		first, err := p.repo.FindBooking(ctx, p.garageA, created.BookingID, false)
		require.NoError(t, err)
		assert.Equal(t, *first.VehicleID, *b.VehicleID, "and the plate finds the vehicle")
	})
}

// TestADeactivatedVehicleIsNotLinkedByAVerifiedBooking: the plate of a vehicle the
// garage deactivated stays on the booking, with no vehicle linked or reactivated,
// as when the plate is another customer's.
func TestADeactivatedVehicleIsNotLinkedByAVerifiedBooking(t *testing.T) {
	t.Parallel()

	p := newPublicWorld(t)

	first, err := p.create(t, "visitor@example.test", "29B-130.13", inDays(2))
	require.NoError(t, err)

	_, err = p.public.Verify(t.Context(), first.BookingID, p.codes.codeOf(first.BookingID))
	require.NoError(t, err)

	_, err = p.pg.Admin.ExecContext(t.Context(), `UPDATE vehicles SET is_active = false WHERE garage_id = $1 AND license_plate_key = '29B13013'`, p.garageA)
	require.NoError(t, err)

	second, err := p.create(t, "visitor@example.test", "29b 130 13", inDays(3))
	require.NoError(t, err)

	_, err = p.public.Verify(t.Context(), second.BookingID, p.codes.codeOf(second.BookingID))
	require.NoError(t, err)

	p.in(t, p.garageA, func(ctx context.Context) {
		b, err := p.repo.FindBooking(ctx, p.garageA, second.BookingID, false)
		require.NoError(t, err)
		require.NotNil(t, b.CustomerID)
		assert.Nil(t, b.VehicleID, "the deactivated vehicle is not linked")
		assert.Equal(t, "29B 130 13", b.VehiclePlate, "the plate stays as typed")
	})

	var active bool

	require.NoError(t, p.pg.Admin.QueryRowContext(t.Context(), `SELECT is_active FROM vehicles WHERE garage_id = $1 AND license_plate_key = '29B13013'`, p.garageA).Scan(&active))
	assert.False(t, active, "and it is not reactivated")
}

// TestTheContactLockSerializesTheLimitChecks is the race the lock order exists
// for (LLD 12.4, D2, D17): a contact with one verified open booking has two
// bookings waiting for their code. Verified at the same moment, only one may
// pass the limit of two.
func TestTheContactLockSerializesTheLimitChecks(t *testing.T) {
	t.Parallel()

	p := newPublicWorld(t)
	email := "visitor@example.test"

	// One verified open booking of the contact already stands.
	first, err := p.create(t, email, "29B-130.13", inDays(2))
	require.NoError(t, err)

	_, err = p.public.Verify(t.Context(), first.BookingID, p.codes.codeOf(first.BookingID))
	require.NoError(t, err)

	// Two more are submitted: the early check lets both through (one open).
	a, err := p.create(t, email, "29B-130.13", inDays(3))
	require.NoError(t, err)

	b, err := p.create(t, email, "29B-130.13", inDays(4))
	require.NoError(t, err)

	results := make(chan error, 2)
	start := make(chan struct{})

	for _, id := range []string{a.BookingID, b.BookingID} {
		go func() {
			<-start

			_, err := p.public.Verify(t.Context(), id, p.codes.codeOf(id))
			results <- err
		}()
	}

	close(start)

	var verified, refused int

	for range 2 {
		err := <-results
		if err == nil {
			verified++

			continue
		}

		appErr, ok := apperror.As(err)
		require.True(t, ok, "%v", err)
		require.Equal(t, usecase.ReasonLimitGarage, appErr.ReasonOrDefault())

		refused++
	}

	assert.Equal(t, 1, verified, "one more booking is verified")
	assert.Equal(t, 1, refused, "the other is refused BOOKING_LIMIT_GARAGE")

	n, err := p.repo.CountOpenPlatform(t.Context(), contactOf(email), "", time.Now())
	require.NoError(t, err)
	assert.Equal(t, 2, n, "never more than two open bookings of one e-mail at a garage")
}

// TestVerifyReChecksTheCapacityUnderTheLocks: the slot may fill while a booking
// waits for its code, for instance by staff overbooking.
func TestVerifyReChecksTheCapacityUnderTheLocks(t *testing.T) {
	t.Parallel()

	p := newPublicWorld(t)

	s := domain.DefaultSettings(p.garageA)
	s.Enabled, s.Slug, s.CapacityPerSlot, s.MinLeadMinutes = true, "qa-gara", 1, 0

	hours := domain.WorkingHours{}
	for _, d := range []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday, time.Sunday} {
		hours[d] = []domain.TimeRange{{Start: 480, End: 720}}
	}

	s.WorkingHours = hours

	p.in(t, p.garageA, func(ctx context.Context) { require.NoError(t, p.repo.SaveSettings(ctx, s)) })

	created, err := p.create(t, "visitor@example.test", "29B-130.13", inDays(2))
	require.NoError(t, err)

	// A second visitor cannot take the held place.
	_, err = p.create(t, "other@example.test", "30F-021.21", inDays(2))
	appErr, ok := apperror.As(err)
	require.True(t, ok)
	assert.Equal(t, usecase.ReasonSlotFull, appErr.ReasonOrDefault())

	// Staff overbook the slot while the visitor reads the e-mail.
	p.save(t, p.newBooking(t, p.garageA, domain.StatusConfirmed, inDays(2)))

	_, err = p.public.Verify(t.Context(), created.BookingID, p.codes.codeOf(created.BookingID))
	appErr, ok = apperror.As(err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, usecase.ReasonSlotFull, appErr.ReasonOrDefault())

	p.in(t, p.garageA, func(ctx context.Context) {
		b, err := p.repo.FindBooking(ctx, p.garageA, created.BookingID, false)
		require.NoError(t, err)
		assert.Equal(t, domain.StatusPendingVerification, b.Status, "the refused booking stays pending, with no customer")
		assert.Nil(t, b.CustomerID)
	})
}

// TestTwoVerificationsOfOneNewEmailEndOnOneCustomer is D7: the walk-in insert is
// ON CONFLICT DO NOTHING on the e-mail index, then selected again.
func TestTwoVerificationsOfOneNewEmailEndOnOneCustomer(t *testing.T) {
	t.Parallel()

	p := newPublicWorld(t)
	request := customerUsecase.WalkInRequest{GarageID: p.garageA, FullName: "QA Visitor", Email: "new@example.test", Phone: "0933000013"}

	inserted, release, loser := make(chan struct{}), make(chan struct{}), make(chan *customerUsecase.WalkInResult, 1)

	var winner *customerUsecase.WalkInResult

	var wg sync.WaitGroup

	wg.Go(func() {
		require.NoError(t, p.tx.WithTransaction(t.Context(), platformdb.GarageScope(p.garageA), func(ctx context.Context) error {
			var err error

			winner, err = p.customers.ResolveWalkIn(ctx, request)
			require.NoError(t, err)

			close(inserted)
			<-release // still uncommitted

			return nil
		}))
	})

	<-inserted

	wg.Go(func() {
		_ = p.tx.WithTransaction(t.Context(), platformdb.GarageScope(p.garageA), func(ctx context.Context) error {
			got, err := p.customers.ResolveWalkIn(ctx, request)
			require.NoError(t, err, "the second verification does not fail on the e-mail index")

			loser <- got

			return nil
		})
	})

	select {
	case <-loser:
		t.Fatal("the second insert did not wait for the first transaction")
	case <-time.After(300 * time.Millisecond):
	}

	close(release)

	got := <-loser

	wg.Wait()

	assert.True(t, winner.Created)
	assert.False(t, got.Created, "the second ended on the first's customer")
	assert.Equal(t, winner.Customer.ID, got.Customer.ID)

	var n int

	require.NoError(t, p.pg.Admin.QueryRowContext(t.Context(), `SELECT count(*) FROM customers WHERE garage_id = $1 AND lower(email) = 'new@example.test'`, p.garageA).Scan(&n))
	assert.Equal(t, 1, n)
}

// TestTwoNewCustomersWithTheSamePhoneBothSucceed is D35: a phone another customer
// took in the same instant makes the insert retry without it, in a savepoint, so
// the transaction stays usable and the booking is flagged.
func TestTwoNewCustomersWithTheSamePhoneBothSucceed(t *testing.T) {
	t.Parallel()

	p := newPublicWorld(t)

	first := customerUsecase.WalkInRequest{GarageID: p.garageA, FullName: "First", Email: "first@example.test", Phone: "0933000099"}
	second := customerUsecase.WalkInRequest{GarageID: p.garageA, FullName: "Second", Email: "second@example.test", Phone: "0933000099"}

	inserted, release, done := make(chan struct{}), make(chan struct{}), make(chan *customerUsecase.WalkInResult, 1)

	var winner *customerUsecase.WalkInResult

	var wg sync.WaitGroup

	wg.Go(func() {
		require.NoError(t, p.tx.WithTransaction(t.Context(), platformdb.GarageScope(p.garageA), func(ctx context.Context) error {
			var err error

			winner, err = p.customers.ResolveWalkIn(ctx, first)
			require.NoError(t, err)

			close(inserted)
			<-release

			return nil
		}))
	})

	<-inserted

	wg.Go(func() {
		require.NoError(t, p.tx.WithTransaction(t.Context(), platformdb.GarageScope(p.garageA), func(ctx context.Context) error {
			got, err := p.customers.ResolveWalkIn(ctx, second)
			require.NoError(t, err, "the unique violation of the phone does not abort the transaction")

			// The transaction is still usable after the rolled-back savepoint.
			var n int

			require.NoError(t, platformdb.QuerierFromContext(ctx, p.pool).QueryRow(ctx, `SELECT 1`).Scan(&n))

			done <- got

			return nil
		}))
	})

	time.Sleep(300 * time.Millisecond) // the second insert waits on the first's phone
	close(release)

	got := <-done

	wg.Wait()

	assert.Equal(t, "+84933000099", *winner.Customer.Phone)
	assert.True(t, got.Created)
	assert.Nil(t, got.Customer.Phone, "created without the phone")
	assert.Equal(t, winner.Customer.ID, got.PhoneOwnerID, "flagged for staff with the customer that owns it")

	var phones int

	require.NoError(t, p.pg.Admin.QueryRowContext(t.Context(),
		fmt.Sprintf(`SELECT count(*) FROM customers WHERE garage_id = '%s' AND phone = '+84933000099'`, p.garageA)).Scan(&phones))
	assert.Equal(t, 1, phones)
}

// TestMatchingRulesOfAVerifiedEmail covers the cases of LLD 12.6: the customer
// with the e-mail is reused whatever the typed phone says, a phone owned by
// another customer is flagged, and a deactivated customer is linked and kept so.
func TestMatchingRulesOfAVerifiedEmail(t *testing.T) {
	t.Parallel()

	p := newPublicWorld(t)

	admin := func(query string, args ...any) {
		t.Helper()

		_, err := p.pg.Admin.ExecContext(t.Context(), query, args...)
		require.NoError(t, err)
	}

	existing, deactivated, phoneOwner := uuid.NewString(), uuid.NewString(), uuid.NewString()

	admin(`INSERT INTO customers (id, garage_id, full_name, email, phone) VALUES ($1, $2, 'An Nguyen', 'customer.an@vietgara.test', '+84911000001')`, existing, p.garageA)
	admin(`INSERT INTO customers (id, garage_id, full_name, email, phone, is_active) VALUES ($1, $2, 'Deact', 'customer.deact@vietgara.test', '+84911000044', false)`, deactivated, p.garageA)
	admin(`INSERT INTO customers (id, garage_id, full_name, phone) VALUES ($1, $2, 'Phone Owner', '+84911000002')`, phoneOwner, p.garageA)

	resolve := func(email, phone string) *customerUsecase.WalkInResult {
		t.Helper()

		var got *customerUsecase.WalkInResult

		p.in(t, p.garageA, func(ctx context.Context) {
			var err error

			got, err = p.customers.ResolveWalkIn(ctx, customerUsecase.WalkInRequest{GarageID: p.garageA, FullName: "Someone Else", Email: email, Phone: phone})
			require.NoError(t, err)
		})

		return got
	}

	reused := resolve("Customer.An@vietgara.test", "0999999999")
	assert.Equal(t, existing, reused.Customer.ID, "case 1: reused, the typed phone and name are not written over it")
	assert.Equal(t, "An Nguyen", reused.Customer.FullName)
	assert.Equal(t, "+84911000001", *reused.Customer.Phone)
	assert.True(t, reused.Customer.IsActive)

	linked := resolve("customer.deact@vietgara.test", "0911000044")
	assert.Equal(t, deactivated, linked.Customer.ID, "case 2: linked, not reactivated")
	assert.False(t, linked.Customer.IsActive)

	flagged := resolve("visitor.bkg021@vietgara.test", "0911000002")
	assert.True(t, flagged.Created, "case 4: a new customer")
	assert.Nil(t, flagged.Customer.Phone, "without the phone that belongs to another customer")
	assert.Equal(t, phoneOwner, flagged.PhoneOwnerID)

	fresh := resolve("visitor.fresh@vietgara.test", "0911000077")
	assert.True(t, fresh.Created, "case 3: both e-mail and phone are new")
	assert.Equal(t, "+84911000077", *fresh.Customer.Phone)
	assert.Empty(t, fresh.PhoneOwnerID)

	var stillInactive bool

	require.NoError(t, p.pg.Admin.QueryRowContext(t.Context(), `SELECT NOT is_active FROM customers WHERE id = $1`, deactivated).Scan(&stillInactive))
	assert.True(t, stillInactive)
}
