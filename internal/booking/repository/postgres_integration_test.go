//go:build integration

package repository_test

import (
	"context"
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
	"github.com/viettechno/vietgara-backend/internal/mocks"
	platformdb "github.com/viettechno/vietgara-backend/internal/platform/db"
	"github.com/viettechno/vietgara-backend/internal/platform/db/pgtest"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

type world struct {
	pg       *pgtest.Postgres
	pool     *platformdb.Pool
	tx       *platformdb.TxManager
	repo     *repository.PostgresRepository
	owner    string
	garageA  string
	garageB  string
	customer string
	vehicle  string
	// customerB belongs to the other garage.
	customerB string
}

func newWorld(t *testing.T) *world {
	t.Helper()

	pg := pgtest.StartMigrated(t)
	w := &world{
		pg: pg, owner: uuid.NewString(), garageA: uuid.NewString(), garageB: uuid.NewString(),
		customer: uuid.NewString(), vehicle: uuid.NewString(), customerB: uuid.NewString(),
	}

	admin := func(query string, args ...any) {
		t.Helper()

		_, err := pg.Admin.ExecContext(t.Context(), query, args...)
		require.NoError(t, err)
	}

	admin(`INSERT INTO users (id, email, full_name) VALUES ($1, 'owner@x.test', 'Owner')`, w.owner)
	admin(`INSERT INTO garages (id, user_id, name) VALUES ($1, $2, 'A')`, w.garageA, w.owner)
	admin(`INSERT INTO garages (id, user_id, name) VALUES ($1, $2, 'B')`, w.garageB, w.owner)
	admin(`INSERT INTO customers (id, garage_id, full_name) VALUES ($1, $2, 'An')`, w.customer, w.garageA)
	admin(`INSERT INTO vehicles (id, garage_id, customer_id, license_plate) VALUES ($1, $2, $3, '51A-111.11')`, w.vehicle, w.garageA, w.customer)
	admin(`INSERT INTO customers (id, garage_id, full_name) VALUES ($1, $2, 'Binh')`, w.customerB, w.garageB)

	w.pool = pg.AppPool(t)
	w.tx = platformdb.NewTxManager(w.pool)
	w.repo = repository.NewPostgresRepository(w.pool)

	return w
}

// in runs fn in a transaction scoped to the garage, like a request.
func (w *world) in(t *testing.T, garage string, fn func(ctx context.Context)) {
	t.Helper()

	require.NoError(t, w.tx.WithTransaction(t.Context(), platformdb.Scope{UserID: w.owner, GarageID: garage}, func(ctx context.Context) error {
		fn(ctx)

		return nil
	}))
}

func (w *world) newBooking(t *testing.T, garage string, status domain.Status, from time.Time) *domain.Booking {
	t.Helper()

	b := domain.NewStaffBooking(uuid.NewString(), garage, from, from.Add(time.Hour), time.Now())
	b.Status, b.JobIDs, b.ContactName, b.VehiclePlate = status, []string{uuid.NewString(), uuid.NewString()}, "An", "51A-111.11"

	if garage == w.garageA {
		b.CustomerID, b.VehicleID = &w.customer, &w.vehicle
	} else {
		b.CustomerID = &w.customerB
	}

	return b
}

func (w *world) save(t *testing.T, b *domain.Booking) {
	t.Helper()

	w.in(t, b.GarageID, func(ctx context.Context) { require.NoError(t, w.repo.CreateBooking(ctx, b)) })
}

func TestSettingsAcrossGaragesAndConstraints(t *testing.T) {
	t.Parallel()

	w := newWorld(t)

	w.in(t, w.garageA, func(ctx context.Context) {
		got, err := w.repo.GetSettings(ctx, w.garageA)
		require.NoError(t, err)
		require.Equal(t, domain.DefaultSettings(w.garageA), got)

		want := domain.DefaultSettings(w.garageA)
		want.Enabled, want.Slug, want.SlotMinutes, want.CapacityPerSlot = true, "qa-gara", 90, 3
		want.WorkingHours = domain.WorkingHours{time.Monday: {{Start: 480, End: 720}, {Start: 810, End: 1050}}, time.Sunday: {{Start: 0, End: 1440}}}
		want.AutoConfirm = true

		require.NoError(t, w.repo.SaveSettings(ctx, want))
		want.CapacityPerSlot = 4
		require.NoError(t, w.repo.SaveSettings(ctx, want), "saving again replaces every column")

		got, err = w.repo.GetSettings(ctx, w.garageA)
		require.NoError(t, err)
		require.Equal(t, want, got)

		want.Slug = ""
		require.NoError(t, w.repo.SaveSettings(ctx, want))
		got, err = w.repo.GetSettings(ctx, w.garageA)
		require.NoError(t, err)
		require.Empty(t, got.Slug, "a slug can be taken away")
	})

	w.in(t, w.garageB, func(ctx context.Context) {
		got, err := w.repo.GetSettings(ctx, w.garageB)
		require.NoError(t, err)
		require.Equal(t, domain.DefaultSettings(w.garageB), got, "another garage's settings are not visible")
	})

	// A slug is unique across garages, whatever its case.
	w.in(t, w.garageA, func(ctx context.Context) {
		s := domain.DefaultSettings(w.garageA)
		s.Slug = "qa-gara"
		require.NoError(t, w.repo.SaveSettings(ctx, s))
	})

	err := w.tx.WithTransaction(t.Context(), platformdb.Scope{UserID: w.owner, GarageID: w.garageB}, func(ctx context.Context) error {
		s := domain.DefaultSettings(w.garageB)
		s.Slug = "qa-gara"

		return w.repo.SaveSettings(ctx, s)
	})
	require.ErrorIs(t, err, domain.ErrSlugTaken)

	// The database refuses what the domain refuses.
	for name, mutate := range map[string]func(*domain.Settings){
		"slot":     func(s *domain.Settings) { s.SlotMinutes = 14 },
		"capacity": func(s *domain.Settings) { s.CapacityPerSlot = 51 },
		"lead":     func(s *domain.Settings) { s.MinLeadMinutes = 10081 },
		"advance":  func(s *domain.Settings) { s.MaxAdvanceDays = 181 },
		"window":   func(s *domain.Settings) { s.CancelWindowMinutes = -1 },
		"slug":     func(s *domain.Settings) { s.Slug = "Bad Slug" },
	} {
		err := w.tx.WithTransaction(t.Context(), platformdb.Scope{UserID: w.owner, GarageID: w.garageB}, func(ctx context.Context) error {
			s := domain.DefaultSettings(w.garageB)
			mutate(&s)

			return w.repo.SaveSettings(ctx, s)
		})
		require.Error(t, err, name)
	}
}

func TestBlockedPeriodsAcrossGarages(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	start := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

	var created, other *domain.BlockedPeriod

	w.in(t, w.garageA, func(ctx context.Context) {
		created = &domain.BlockedPeriod{GarageID: w.garageA, StartsAt: start, EndsAt: start.Add(24 * time.Hour), Reason: "New year"}
		require.NoError(t, w.repo.CreateBlocked(ctx, created))
		require.NotEmpty(t, created.ID)

		other = &domain.BlockedPeriod{GarageID: w.garageA, StartsAt: start.AddDate(0, 0, -30), EndsAt: start.AddDate(0, 0, -29)}
		require.NoError(t, w.repo.CreateBlocked(ctx, other))

		all, err := w.repo.ListBlocked(ctx, w.garageA, nil)
		require.NoError(t, err)
		require.Len(t, all, 2)
		require.Equal(t, other.ID, all[0].ID, "oldest start first")

		upcoming, err := w.repo.ListBlocked(ctx, w.garageA, &start)
		require.NoError(t, err)
		require.Len(t, upcoming, 1)

		over, err := w.repo.BlockedOverlapping(ctx, w.garageA, start.Add(23*time.Hour), start.Add(25*time.Hour))
		require.NoError(t, err)
		require.Len(t, over, 1)

		none, err := w.repo.BlockedOverlapping(ctx, w.garageA, start.Add(24*time.Hour), start.Add(48*time.Hour))
		require.NoError(t, err)
		require.Empty(t, none, "a slot that starts as the period ends")

		created.Reason, created.EndsAt = "Tet", start.Add(48*time.Hour)
		require.NoError(t, w.repo.UpdateBlocked(ctx, created))

		got, err := w.repo.FindBlocked(ctx, w.garageA, created.ID)
		require.NoError(t, err)
		require.Equal(t, "Tet", got.Reason)
		require.True(t, got.EndsAt.Equal(start.Add(48*time.Hour)))
	})

	w.in(t, w.garageB, func(ctx context.Context) {
		_, err := w.repo.FindBlocked(ctx, w.garageB, created.ID)
		require.ErrorIs(t, err, domain.ErrBlockedNotFound, "another garage's period is not visible")

		all, err := w.repo.ListBlocked(ctx, w.garageB, nil)
		require.NoError(t, err)
		require.Empty(t, all)

		require.ErrorIs(t, w.repo.DeleteBlocked(ctx, w.garageB, created.ID), domain.ErrBlockedNotFound)
	})

	err := w.tx.WithTransaction(t.Context(), platformdb.Scope{UserID: w.owner, GarageID: w.garageA}, func(ctx context.Context) error {
		return w.repo.CreateBlocked(ctx, &domain.BlockedPeriod{GarageID: w.garageA, StartsAt: start, EndsAt: start})
	})
	require.Error(t, err, "the database refuses a period that does not end after it starts")

	w.in(t, w.garageA, func(ctx context.Context) {
		require.NoError(t, w.repo.DeleteBlocked(ctx, w.garageA, created.ID))
		require.ErrorIs(t, w.repo.DeleteBlocked(ctx, w.garageA, created.ID), domain.ErrBlockedNotFound)
	})
}

func TestBookingRoundTripAndEveryColumn(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	start := time.Date(2027, 1, 5, 3, 0, 0, 0, time.UTC)
	b := w.newBooking(t, w.garageA, domain.StatusRequested, start)
	email, phone := "an@example.test", "+84911000001"
	b.ContactEmail, b.ContactPhone, b.ContactHash, b.Description, b.Locale = &email, &phone, []byte{1, 2, 3}, "Brake noise", "en"
	w.save(t, b)

	w.in(t, w.garageA, func(ctx context.Context) {
		got, err := w.repo.FindBooking(ctx, w.garageA, b.ID, false)
		require.NoError(t, err)
		require.Equal(t, b.JobIDs, got.JobIDs)
		require.Equal(t, domain.StatusRequested, got.Status)
		require.Equal(t, domain.SourceStaff, got.Source)
		require.Equal(t, w.customer, *got.CustomerID)
		require.Equal(t, []byte{1, 2, 3}, got.ContactHash)
		require.Equal(t, "en", got.Locale)
		require.True(t, got.StartsAt.Equal(start))
		require.Nil(t, got.ArrivedAt)

		// Every mutable column is written.
		now := time.Now().UTC().Truncate(time.Microsecond)
		hold, reason, by, kind, target := now.Add(time.Minute), "because", "staff", "quote", uuid.NewString()
		other := uuid.NewString()
		got.Status, got.StartsAt, got.EndsAt = domain.StatusCancelled, start.Add(time.Hour), start.Add(2*time.Hour)
		got.CustomerID, got.VehicleID, got.ContactName = &w.customer, nil, "Binh"
		got.ContactEmail, got.ContactPhone, got.ContactHash = nil, nil, nil
		got.VehiclePlate, got.JobIDs, got.Description, got.HoldExpiresAt, got.Locale = "29B-130.13", []string{other}, "x", &hold, "vi"
		got.ConfirmedAt, got.ArrivedAt, got.ReminderSentAt, got.RescheduledAt = &now, &now, &now, &now
		got.CancelledBy, got.StatusReason, got.ConvertedToType, got.ConvertedToID = &by, &reason, &kind, &target
		require.NoError(t, w.repo.SaveBooking(ctx, got))

		again, err := w.repo.FindBooking(ctx, w.garageA, b.ID, true)
		require.NoError(t, err)
		require.Equal(t, got.Status, again.Status)
		require.True(t, again.StartsAt.Equal(got.StartsAt))
		require.True(t, again.EndsAt.Equal(got.EndsAt))
		require.Nil(t, again.VehicleID)
		require.Equal(t, "Binh", again.ContactName)
		require.Nil(t, again.ContactEmail)
		require.Nil(t, again.ContactPhone)
		require.Nil(t, again.ContactHash)
		require.Equal(t, "29B-130.13", again.VehiclePlate)
		require.Equal(t, []string{other}, again.JobIDs)
		require.Equal(t, "x", again.Description)
		require.True(t, again.HoldExpiresAt.Equal(hold))
		require.Equal(t, "vi", again.Locale)
		require.True(t, again.ConfirmedAt.Equal(now) && again.ArrivedAt.Equal(now) && again.ReminderSentAt.Equal(now) && again.RescheduledAt.Equal(now))
		require.Equal(t, "staff", *again.CancelledBy)
		require.Equal(t, "because", *again.StatusReason)
		require.Equal(t, "quote", *again.ConvertedToType)
		require.Equal(t, target, *again.ConvertedToID)
	})

	w.in(t, w.garageB, func(ctx context.Context) {
		_, err := w.repo.FindBooking(ctx, w.garageB, b.ID, false)
		require.ErrorIs(t, err, domain.ErrBookingNotFound, "another garage's booking is not visible")

		b.GarageID = w.garageB
		require.ErrorIs(t, w.repo.SaveBooking(ctx, b), domain.ErrBookingNotFound)
	})
}

func TestBookingConstraints(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	start := time.Date(2027, 1, 5, 3, 0, 0, 0, time.UTC)

	try := func(mutate func(*domain.Booking)) error {
		b := w.newBooking(t, w.garageA, domain.StatusConfirmed, start)
		mutate(b)

		return w.tx.WithTransaction(t.Context(), platformdb.Scope{UserID: w.owner, GarageID: w.garageA}, func(ctx context.Context) error {
			return w.repo.CreateBooking(ctx, b)
		})
	}

	require.NoError(t, try(func(*domain.Booking) {}))
	require.Error(t, try(func(b *domain.Booking) { b.EndsAt = b.StartsAt }), "a booking ends after it starts")
	require.Error(t, try(func(b *domain.Booking) { b.JobIDs = nil }), "from 1 job")
	require.Error(t, try(func(b *domain.Booking) {
		b.JobIDs = make([]string, 11)
		for i := range b.JobIDs {
			b.JobIDs[i] = uuid.NewString()
		}
	}), "to 10 jobs")
	require.Error(t, try(func(b *domain.Booking) { b.CustomerID = nil }), "a customer, unless it waits for verification")
	require.NoError(t, try(func(b *domain.Booking) { b.CustomerID, b.Status = nil, domain.StatusPendingVerification }))
	require.Error(t, try(func(b *domain.Booking) { b.CancelledBy = new("nobody") }))
	require.Error(t, try(func(b *domain.Booking) { b.ConvertedToType = new("invoice") }))

	other := uuid.NewString()

	require.Error(t, try(func(b *domain.Booking) { b.CustomerID = &other }), "a customer of the garage")
}

func TestCustomersAndVehiclesWithBookingsCannotBeDeleted(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	b := w.newBooking(t, w.garageA, domain.StatusConfirmed, time.Date(2027, 1, 5, 3, 0, 0, 0, time.UTC))
	w.save(t, b)

	_, err := w.pg.Admin.ExecContext(t.Context(), `DELETE FROM vehicles WHERE id = $1`, w.vehicle)
	require.Error(t, err, "ON DELETE RESTRICT: the vehicle is referenced by a booking")

	_, err = w.pg.Admin.ExecContext(t.Context(), `DELETE FROM customers WHERE id = $1`, w.customer)
	require.Error(t, err, "ON DELETE RESTRICT: the customer is referenced by a booking")

	w.in(t, w.garageA, func(ctx context.Context) {
		used, err := w.repo.ReferencesCustomer(ctx, w.garageA, w.customer, nil)
		require.NoError(t, err)
		require.True(t, used)

		used, err = w.repo.ReferencesCustomer(ctx, w.garageA, "", []string{w.vehicle})
		require.NoError(t, err)
		require.True(t, used)

		used, err = w.repo.ReferencesCustomer(ctx, w.garageA, uuid.NewString(), []string{uuid.NewString()})
		require.NoError(t, err)
		require.False(t, used)

		ids, err := w.repo.ReferencedVehicleIDs(ctx, w.garageA, []string{w.vehicle, uuid.NewString()})
		require.NoError(t, err)
		require.Equal(t, []string{w.vehicle}, ids)
	})

	w.in(t, w.garageB, func(ctx context.Context) {
		used, err := w.repo.ReferencesCustomer(ctx, w.garageB, w.customer, []string{w.vehicle})
		require.NoError(t, err)
		require.False(t, used, "another garage's bookings are not seen")
	})
}

func TestListAndHeldPlaces(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	day := time.Date(2027, 1, 5, 3, 0, 0, 0, time.UTC)
	now := time.Now()
	live, expired := now.Add(10*time.Minute), now.Add(-time.Minute)

	holding := map[domain.Status]bool{
		domain.StatusRequested: true, domain.StatusConfirmed: true, domain.StatusArrived: true, domain.StatusConverted: true,
		domain.StatusRejected: false, domain.StatusCancelled: false, domain.StatusNoShow: false,
	}

	for status := range holding {
		w.save(t, w.newBooking(t, w.garageA, status, day))
	}

	// An unverified booking holds its place while its hold is live.
	for _, hold := range []time.Time{live, expired} {
		b := w.newBooking(t, w.garageA, domain.StatusPendingVerification, day)
		b.CustomerID, b.HoldExpiresAt = nil, &hold
		w.save(t, b)
	}

	w.save(t, w.newBooking(t, w.garageA, domain.StatusConfirmed, day.Add(5*time.Hour))) // another slot
	w.save(t, w.newBooking(t, w.garageB, domain.StatusConfirmed, day))                  // another garage

	w.in(t, w.garageA, func(ctx context.Context) {
		n, err := w.countHeld(ctx, w.garageA, day, day.Add(time.Hour), now, "")
		require.NoError(t, err)
		assert.Equal(t, 5, n, "requested, confirmed, arrived, converted and one live hold")

		held, err := w.repo.HeldIntervals(ctx, w.garageA, day, day.Add(6*time.Hour), now, "")
		require.NoError(t, err)
		assert.Len(t, held, 6)

		// A booking that ends as the slot starts does not overlap it.
		n, err = w.countHeld(ctx, w.garageA, day.Add(time.Hour), day.Add(2*time.Hour), now, "")
		require.NoError(t, err)
		assert.Zero(t, n)

		all, err := w.repo.ListBookings(ctx, w.garageA, day.Add(-time.Hour), day.Add(24*time.Hour), "")
		require.NoError(t, err)
		assert.Len(t, all, 8, "every status but pending_verification, as a calendar shows")

		requested, err := w.repo.ListBookings(ctx, w.garageA, day.Add(-time.Hour), day.Add(24*time.Hour), domain.StatusRequested)
		require.NoError(t, err)
		assert.Len(t, requested, 1)

		pending, err := w.repo.ListBookings(ctx, w.garageA, day.Add(-time.Hour), day.Add(24*time.Hour), domain.StatusPendingVerification)
		require.NoError(t, err)
		assert.Len(t, pending, 2, "asked for by name")

		none, err := w.repo.ListBookings(ctx, w.garageA, day.Add(24*time.Hour), day.Add(48*time.Hour), "")
		require.NoError(t, err)
		assert.Empty(t, none)

		excluded := requested[0].ID
		n, err = w.countHeld(ctx, w.garageA, day, day.Add(time.Hour), now, excluded)
		require.NoError(t, err)
		assert.Equal(t, 4, n, "a booking being moved does not count against itself")
	})

	w.in(t, w.garageB, func(ctx context.Context) {
		n, err := w.countHeld(ctx, w.garageB, day, day.Add(time.Hour), now, "")
		require.NoError(t, err)
		assert.Equal(t, 1, n, "only its own")
	})
}

// TestTheDayLockSerializesTwoRequests is the heart of FR-BKG-02: a second
// transaction asking for the lock of the same garage and local day waits for the
// first to end, and a lock of another day does not wait.
func TestTheDayLockSerializesTwoRequests(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	day := time.Date(2027, 1, 5, 0, 0, 0, 0, time.UTC)
	holding, release, locked := make(chan struct{}), make(chan struct{}), make(chan struct{})

	var wg sync.WaitGroup

	wg.Go(func() {
		_ = w.tx.WithTransaction(t.Context(), platformdb.Scope{UserID: w.owner, GarageID: w.garageA}, func(ctx context.Context) error {
			if err := w.repo.LockDay(ctx, w.garageA, day); err != nil {
				return err
			}

			close(holding)
			<-release

			return nil
		})
	})

	<-holding

	wg.Go(func() {
		_ = w.tx.WithTransaction(t.Context(), platformdb.Scope{UserID: w.owner, GarageID: w.garageA}, func(ctx context.Context) error {
			err := w.repo.LockDay(ctx, w.garageA, day)

			close(locked)

			return err
		})
	})

	// Another day is free at once.
	w.in(t, w.garageA, func(ctx context.Context) { require.NoError(t, w.repo.LockDay(ctx, w.garageA, day.AddDate(0, 0, 1))) })

	select {
	case <-locked:
		t.Fatal("the second request got the lock of the day while the first held it")
	case <-time.After(300 * time.Millisecond):
	}

	close(release)

	select {
	case <-locked:
	case <-time.After(10 * time.Second):
		t.Fatal("the second request never got the lock after the first ended")
	}

	wg.Wait()
}

type fakeCustomers struct{ customer usecase.CustomerView }

func (f fakeCustomers) Customer(context.Context, string, string) (usecase.CustomerView, error) {
	return f.customer, nil
}

func (f fakeCustomers) Vehicle(_ context.Context, _, id string) (usecase.VehicleView, error) {
	return usecase.VehicleView{ID: id, CustomerID: f.customer.ID, Plate: "51A-111.11", Active: true}, nil
}

func (f fakeCustomers) InactiveIDs(context.Context, string, []string) (map[string]bool, error) {
	return nil, nil
}

func (f fakeCustomers) CreateWalkIn(context.Context, string, string, usecase.Contact) (usecase.CustomerView, error) {
	return f.customer, nil
}

func (f fakeCustomers) VehicleByPlate(context.Context, string, string, string, string) (usecase.VehicleView, error) {
	return usecase.VehicleView{}, nil
}

type fakeJobs struct{}

func (fakeJobs) CheckActive(context.Context, string, []string) error { return nil }

func (fakeJobs) Active(context.Context, string) ([]usecase.JobView, error) { return nil, nil }

func (fakeJobs) Named(context.Context, string, []string) ([]usecase.JobView, error) { return nil, nil }

func (fakeJobs) Needs(context.Context, string, []string) ([]usecase.JobNeedView, error) {
	return nil, nil
}

// fakeEvents drops the events: this suite looks at the rows.
type fakeEvents struct{}

func (fakeEvents) Publish(context.Context, string, string, string, any) error { return nil }

// TestTwoConcurrentRequestsForTheLastPlace is the Definition of Done of Release
// 14.0: with a capacity of 2 and one place taken, two requests for the last
// place produce one booking and one BOOKING_SLOT_FULL refusal.
func TestTwoConcurrentRequestsForTheLastPlace(t *testing.T) {
	t.Parallel()

	w := newWorld(t)

	garages := mocks.NewMockBookingGarageReader(t)
	garages.EXPECT().Timezone(mock.Anything, w.garageA).Return("Asia/Ho_Chi_Minh", nil)

	audit := mocks.NewMockBookingAuditLogger(t)
	audit.EXPECT().Record(mock.Anything, mock.Anything).Return(nil)

	uc := usecase.New(usecase.Deps{
		Repo: w.repo, Garages: garages, Audit: audit, Jobs: fakeJobs{}, Events: fakeEvents{},
		Customers: fakeCustomers{customer: usecase.CustomerView{ID: w.customer, Name: "An", Active: true}},
	})

	hcm := time.FixedZone("ICT", 7*3600)
	tomorrow := time.Now().In(hcm).AddDate(0, 0, 2)
	slot := time.Date(tomorrow.Year(), tomorrow.Month(), tomorrow.Day(), 10, 0, 0, 0, hcm)

	// Every weekday, 08:00 to 12:00, one-hour slots, capacity 2.
	hours := domain.WorkingHours{}
	for _, d := range []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday, time.Sunday} {
		hours[d] = []domain.TimeRange{{Start: 480, End: 720}}
	}

	s := domain.DefaultSettings(w.garageA)
	s.WorkingHours = hours

	w.in(t, w.garageA, func(ctx context.Context) { require.NoError(t, w.repo.SaveSettings(ctx, s)) })
	w.save(t, w.newBooking(t, w.garageA, domain.StatusConfirmed, slot)) // one place taken

	request := func() error {
		return w.tx.WithTransaction(t.Context(), platformdb.Scope{UserID: w.owner, GarageID: w.garageA}, func(ctx context.Context) error {
			_, err := uc.Create(ctx, usecase.CreateRequest{
				GarageID: w.garageA, ActorID: w.owner, CustomerID: w.customer, VehicleID: w.vehicle, JobIDs: []string{uuid.NewString()}, StartsAt: slot,
			})

			return err
		})
	}

	results := make(chan error, 2)
	start := make(chan struct{})

	for range 2 {
		go func() {
			<-start

			results <- request()
		}()
	}

	close(start)

	var created, full int

	for range 2 {
		err := <-results

		switch err {
		case nil:
			created++
		default:
			appErr, ok := apperror.As(err)
			require.True(t, ok, "%v", err)
			require.Equal(t, usecase.ReasonSlotFull, appErr.ReasonOrDefault())

			full++
		}
	}

	assert.Equal(t, 1, created, "one booking is created")
	assert.Equal(t, 1, full, "one request is refused BOOKING_SLOT_FULL")

	w.in(t, w.garageA, func(ctx context.Context) {
		n, err := w.countHeld(ctx, w.garageA, slot, slot.Add(time.Hour), time.Now(), "")
		require.NoError(t, err)
		assert.Equal(t, 2, n, "the slot holds its capacity and no more")
	})
}

// TestDeletingTheOwnerDeletesTheirBookingsToo: the foreign keys that keep a
// customer or vehicle from being deleted under a booking must not block the
// cascade that removes a whole garage (the purge of test users deletes a user,
// and with them their garages, customers, vehicles and bookings).
func TestDeletingTheOwnerDeletesTheirBookingsToo(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	w.save(t, w.newBooking(t, w.garageA, domain.StatusConfirmed, time.Date(2027, 1, 5, 3, 0, 0, 0, time.UTC)))
	w.save(t, w.newBooking(t, w.garageB, domain.StatusRequested, time.Date(2027, 1, 5, 3, 0, 0, 0, time.UTC)))

	_, err := w.pg.Admin.ExecContext(t.Context(), `DELETE FROM users WHERE id = $1`, w.owner)
	require.NoError(t, err)

	var left int

	require.NoError(t, w.pg.Admin.QueryRowContext(t.Context(), `SELECT count(*) FROM bookings`).Scan(&left))
	require.Zero(t, left)
}

// TestAnonymizeCustomerClearsWhatABookingCopied is PD-06 for bookings: the
// contact details, the plate and the description go, the booking stays.
func TestAnonymizeCustomerClearsWhatABookingCopied(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	start := time.Date(2027, 1, 5, 3, 0, 0, 0, time.UTC)

	b := w.newBooking(t, w.garageA, domain.StatusConfirmed, start)
	email, phone := "an@example.test", "+84911000001"
	b.ContactEmail, b.ContactPhone, b.ContactHash, b.Description = &email, &phone, []byte{1, 2, 3}, "Brake noise"
	w.save(t, b)

	other := w.newBooking(t, w.garageB, domain.StatusConfirmed, start)
	other.ContactEmail = &email
	w.save(t, other)

	w.in(t, w.garageA, func(ctx context.Context) {
		require.NoError(t, w.repo.AnonymizeCustomer(ctx, w.garageA, w.customer))
		require.NoError(t, w.repo.AnonymizeCustomer(ctx, w.garageA, w.customer), "idempotent")

		got, err := w.repo.FindBooking(ctx, w.garageA, b.ID, false)
		require.NoError(t, err)
		assert.Equal(t, domain.AnonymizedName, got.ContactName)
		assert.Equal(t, domain.AnonymizedPlate, got.VehiclePlate)
		assert.Nil(t, got.ContactEmail)
		assert.Nil(t, got.ContactPhone)
		assert.Nil(t, got.ContactHash)
		assert.Empty(t, got.Description)
		assert.Equal(t, domain.StatusConfirmed, got.Status, "the booking itself stays")
		assert.Equal(t, w.customer, *got.CustomerID)
	})

	w.in(t, w.garageB, func(ctx context.Context) {
		got, err := w.repo.FindBooking(ctx, w.garageB, other.ID, false)
		require.NoError(t, err)
		assert.NotNil(t, got.ContactEmail, "another garage's booking is not touched")
	})
}

func TestReferencesJobAndHeldIntervalsLeaveOutTheMovedBooking(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	start := time.Date(2027, 1, 5, 3, 0, 0, 0, time.UTC)
	b := w.newBooking(t, w.garageA, domain.StatusCancelled, start)
	w.save(t, b)

	w.in(t, w.garageA, func(ctx context.Context) {
		used, err := w.repo.ReferencesJob(ctx, w.garageA, b.JobIDs[1])
		require.NoError(t, err)
		assert.True(t, used, "a booking of any status names the job")

		used, err = w.repo.ReferencesJob(ctx, w.garageA, uuid.NewString())
		require.NoError(t, err)
		assert.False(t, used)

		held := w.newBooking(t, w.garageA, domain.StatusConfirmed, start)
		require.NoError(t, w.repo.CreateBooking(ctx, held))

		all, err := w.repo.HeldIntervals(ctx, w.garageA, start, start.Add(time.Hour), time.Now(), "")
		require.NoError(t, err)
		assert.Len(t, all, 1)

		without, err := w.repo.HeldIntervals(ctx, w.garageA, start, start.Add(time.Hour), time.Now(), held.ID)
		require.NoError(t, err)
		assert.Empty(t, without, "the booking being moved does not hold the place it leaves")
	})

	w.in(t, w.garageB, func(ctx context.Context) {
		used, err := w.repo.ReferencesJob(ctx, w.garageB, b.JobIDs[0])
		require.NoError(t, err)
		assert.False(t, used, "another garage's bookings are not seen")
	})
}

// countHeld counts the bookings that hold a place in [from, to), leaving out the
// booking exclude, from the held intervals the slots are computed from.
func (w *world) countHeld(ctx context.Context, garageID string, from, to, now time.Time, exclude string) (int, error) {
	held, err := w.repo.HeldIntervals(ctx, garageID, from, to, now, exclude)
	if err != nil {
		return 0, err
	}

	n := 0

	for _, h := range held {
		if h.Overlaps(from, to) {
			n++
		}
	}

	return n, nil
}
