//go:build integration

package repository_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/internal/booking/usecase"
	"github.com/viettechno/vietgara-backend/internal/mocks"
	platformdb "github.com/viettechno/vietgara-backend/internal/platform/db"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
	"github.com/viettechno/vietgara-backend/pkg/baytype"
)

func (w *world) newBay(t *testing.T, garage, name string, kind baytype.Type, order int) *domain.Bay {
	t.Helper()

	b := &domain.Bay{ID: uuid.NewString(), GarageID: garage, Name: name, Type: kind, IsActive: true, SortOrder: order}
	w.in(t, garage, func(ctx context.Context) { require.NoError(t, w.repo.CreateBay(ctx, b)) })

	return b
}

// try runs fn in a transaction scoped to the garage and returns its error: a
// statement the database refuses aborts the transaction, so each goes alone.
func (w *world) try(t *testing.T, garage string, fn func(ctx context.Context) error) error {
	t.Helper()

	return w.tx.WithTransaction(t.Context(), platformdb.Scope{UserID: w.owner, GarageID: garage}, fn)
}

func TestBaysAreKeptPerGarage(t *testing.T) {
	t.Parallel()

	w := newWorld(t)

	second := w.newBay(t, w.garageA, "Lift 2", baytype.Lift, 2)
	first := w.newBay(t, w.garageA, "Lift 1", baytype.Lift, 1)
	booth := w.newBay(t, w.garageA, "Booth", baytype.PaintBooth, 1)
	other := w.newBay(t, w.garageB, "Lift 1", baytype.Lift, 1) // the same name in another garage

	assert.False(t, first.CreatedAt.IsZero())

	w.in(t, w.garageA, func(ctx context.Context) {
		got, err := w.repo.ListBays(ctx, w.garageA, false)
		require.NoError(t, err)
		require.Len(t, got, 3)
		assert.Equal(t, []string{booth.ID, first.ID, second.ID}, []string{got[0].ID, got[1].ID, got[2].ID}, "by sort order, then name")
	})

	// A name is unique in a garage whatever its case.
	err := w.try(t, w.garageA, func(ctx context.Context) error {
		return w.repo.CreateBay(ctx, &domain.Bay{ID: uuid.NewString(), GarageID: w.garageA, Name: "LIFT 1", Type: baytype.Wash, IsActive: true})
	})
	require.ErrorIs(t, err, domain.ErrBayNameTaken)

	w.in(t, w.garageA, func(ctx context.Context) {
		// A bay can be renamed to a free name, deactivated and found again.
		first.Name, first.IsActive, first.SortOrder, first.Type = "Front lift", false, 7, baytype.Alignment
		require.NoError(t, w.repo.SaveBay(ctx, first))

		found, err := w.repo.FindBay(ctx, w.garageA, first.ID, true)
		require.NoError(t, err)
		assert.Equal(t, "Front lift", found.Name)
		assert.False(t, found.IsActive)
		assert.Equal(t, 7, found.SortOrder)
		assert.Equal(t, baytype.Alignment, found.Type)

		active, err := w.repo.ActiveBays(ctx, w.garageA, true)
		require.NoError(t, err)
		assert.Len(t, active, 2, "the inactive one is left out")

		all, err := w.repo.ListBays(ctx, w.garageA, true)
		require.NoError(t, err)
		assert.Len(t, all, 3)

		_, err = w.repo.FindBay(ctx, w.garageA, uuid.NewString(), false)
		require.ErrorIs(t, err, domain.ErrBayNotFound)

		require.ErrorIs(t, w.repo.SaveBay(ctx, &domain.Bay{ID: uuid.NewString(), GarageID: w.garageA, Name: "x", Type: baytype.Lift}), domain.ErrBayNotFound)
	})

	first.Name = "Lift 2"

	require.ErrorIs(t, w.try(t, w.garageA, func(ctx context.Context) error { return w.repo.SaveBay(ctx, first) }), domain.ErrBayNameTaken)

	w.in(t, w.garageB, func(ctx context.Context) {
		// Row-level security: the other garage sees its own bay only, and not the
		// one of garage A even by id.
		got, err := w.repo.ListBays(ctx, w.garageB, true)
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, other.ID, got[0].ID)

		_, err = w.repo.FindBay(ctx, w.garageA, second.ID, false)
		require.ErrorIs(t, err, domain.ErrBayNotFound)
	})
}

func TestBookingsKeepTheirBayAndTechnician(t *testing.T) {
	t.Parallel()

	w := newWorld(t)

	bay := w.newBay(t, w.garageA, "Lift 1", baytype.Lift, 1)
	foreign := w.newBay(t, w.garageB, "Lift B", baytype.Lift, 1)
	day := time.Now().Add(48 * time.Hour).Truncate(time.Hour)

	b := w.newBooking(t, w.garageA, domain.StatusConfirmed, day)
	b.BayID, b.TechnicianID = &bay.ID, &w.owner
	w.save(t, b)

	plain := w.newBooking(t, w.garageA, domain.StatusConfirmed, day.Add(5*time.Hour))
	w.save(t, plain)

	w.in(t, w.garageA, func(ctx context.Context) {
		got, err := w.repo.FindBooking(ctx, w.garageA, b.ID, false)
		require.NoError(t, err)
		require.NotNil(t, got.BayID)
		assert.Equal(t, bay.ID, *got.BayID)
		assert.Equal(t, w.owner, *got.TechnicianID)

		// Saving writes the bay and the technician back, and clears them.
		got.BayID, got.TechnicianID = nil, nil
		require.NoError(t, w.repo.SaveBooking(ctx, got))

		again, err := w.repo.FindBooking(ctx, w.garageA, b.ID, false)
		require.NoError(t, err)
		assert.Nil(t, again.BayID)
		assert.Nil(t, again.TechnicianID)

		again.BayID, again.TechnicianID = &bay.ID, &w.owner
		require.NoError(t, w.repo.SaveBooking(ctx, again))

		held, err := w.repo.HeldIntervals(ctx, w.garageA, day, day.Add(time.Hour), time.Now(), "")
		require.NoError(t, err)
		require.Len(t, held, 1)
		assert.Equal(t, domain.Held{ID: b.ID, StartsAt: held[0].StartsAt, EndsAt: held[0].EndsAt, BayID: bay.ID, TechnicianID: w.owner, JobIDs: b.JobIDs}, held[0])

		held, err = w.repo.HeldIntervals(ctx, w.garageA, day, day.Add(6*time.Hour), time.Now(), "")
		require.NoError(t, err)
		require.Len(t, held, 2)
		assert.Empty(t, held[1].BayID, "a booking with no bay has an empty bay id")
	})

	t.Run("the bookings that keep a bay in use", func(t *testing.T) {
		now := time.Now()

		// Cancelled, ended and unverified-with-an-expired-hold bookings do not.
		cancelled := w.newBooking(t, w.garageA, domain.StatusCancelled, day.Add(time.Hour))
		cancelled.BayID = &bay.ID
		w.save(t, cancelled)

		past := w.newBooking(t, w.garageA, domain.StatusConfirmed, now.Add(-5*time.Hour))
		past.BayID = &bay.ID
		w.save(t, past)

		expired := w.newBooking(t, w.garageA, domain.StatusPendingVerification, day.Add(2*time.Hour))
		expired.BayID, expired.CustomerID, expired.HoldExpiresAt = &bay.ID, nil, new(now.Add(-time.Minute))
		w.save(t, expired)

		live := w.newBooking(t, w.garageA, domain.StatusPendingVerification, day.Add(3*time.Hour))
		live.BayID, live.CustomerID, live.HoldExpiresAt = &bay.ID, nil, new(now.Add(10*time.Minute))
		w.save(t, live)

		// A converted booking holds its bay like any held one (heldStatuses).
		converted := w.newBooking(t, w.garageA, domain.StatusConverted, day.Add(4*time.Hour))
		converted.BayID, converted.ConvertedToType, converted.ConvertedToID = &bay.ID, new("repair_order"), new(uuid.NewString())
		w.save(t, converted)

		w.in(t, w.garageA, func(ctx context.Context) {
			ids, err := w.repo.FutureBookingIDsOfBay(ctx, w.garageA, bay.ID, now, 20)
			require.NoError(t, err)
			assert.Equal(t, []string{b.ID, live.ID, converted.ID}, ids, "soonest first, the converted one too")

			ids, err = w.repo.FutureBookingIDsOfBay(ctx, w.garageA, bay.ID, now, 1)
			require.NoError(t, err)
			assert.Equal(t, []string{b.ID}, ids, "at most the limit")
		})
	})

	t.Run("a booking cannot hold the bay of another garage", func(t *testing.T) {
		bad := w.newBooking(t, w.garageA, domain.StatusConfirmed, day.Add(8*time.Hour))
		bad.BayID = &foreign.ID

		err := w.try(t, w.garageA, func(ctx context.Context) error { return w.repo.CreateBooking(ctx, bad) })
		assert.Error(t, err, "the composite key refuses a bay of another garage")
	})

	t.Run("a bay with bookings cannot be deleted", func(t *testing.T) {
		_, err := w.pg.Admin.ExecContext(t.Context(), `DELETE FROM bays WHERE id = $1`, bay.ID)
		require.Error(t, err)
	})
}

// liftJobs says every job needs a lift for the slot: an hour.
type liftJobs struct{}

func (liftJobs) CheckActive(context.Context, string, []string) error { return nil }

func (liftJobs) Active(context.Context, string) ([]usecase.JobView, error) { return nil, nil }

func (liftJobs) Named(_ context.Context, _ string, ids []string) ([]usecase.JobView, error) {
	out := make([]usecase.JobView, len(ids))
	for i, id := range ids {
		out[i] = usecase.JobView{ID: id, DurationMinutes: 60, BayType: baytype.Lift}
	}

	return out, nil
}

func (liftJobs) Needs(_ context.Context, _ string, ids []string) ([]usecase.JobNeedView, error) {
	out := make([]usecase.JobNeedView, len(ids))
	for i, id := range ids {
		out[i] = usecase.JobNeedView{ID: id, DurationMinutes: 60, BayType: baytype.Lift}
	}

	return out, nil
}

// TestTwoConcurrentRequestsForTheLastLift is the Definition of Done of Release
// 14.3: with two lifts and one paint booth, a third request for the hour of the
// two lifts is refused, and two requests for the last lift produce one booking and
// one BOOKING_SLOT_FULL; no lift is ever held twice.
func TestTwoConcurrentRequestsForTheLastLift(t *testing.T) {
	t.Parallel()

	w := newWorld(t)

	lift1 := w.newBay(t, w.garageA, "Lift 1", baytype.Lift, 1)
	lift2 := w.newBay(t, w.garageA, "Lift 2", baytype.Lift, 2)
	w.newBay(t, w.garageA, "Booth", baytype.PaintBooth, 3)

	garages := mocks.NewMockBookingGarageReader(t)
	garages.EXPECT().Timezone(mock.Anything, w.garageA).Return("Asia/Ho_Chi_Minh", nil)

	audit := mocks.NewMockBookingAuditLogger(t)
	audit.EXPECT().Record(mock.Anything, mock.Anything).Return(nil)

	uc := usecase.New(usecase.Deps{
		Repo: w.repo, Garages: garages, Audit: audit, Jobs: liftJobs{}, Events: fakeEvents{},
		Customers: fakeCustomers{customer: usecase.CustomerView{ID: w.customer, Name: "An", Active: true}},
	})

	hcm := time.FixedZone("ICT", 7*3600)
	tomorrow := time.Now().In(hcm).AddDate(0, 0, 2)
	slot := time.Date(tomorrow.Year(), tomorrow.Month(), tomorrow.Day(), 10, 0, 0, 0, hcm)

	hours := domain.WorkingHours{}
	for _, d := range []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday, time.Sunday} {
		hours[d] = []domain.TimeRange{{Start: 480, End: 720}}
	}

	s := domain.DefaultSettings(w.garageA)
	s.WorkingHours = hours

	w.in(t, w.garageA, func(ctx context.Context) { require.NoError(t, w.repo.SaveSettings(ctx, s)) })

	// The first lift is taken: one lift is left for the two concurrent requests.
	taken := w.newBooking(t, w.garageA, domain.StatusConfirmed, slot)
	taken.BayID = &lift1.ID
	w.save(t, taken)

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
		if err == nil {
			created++

			continue
		}

		appErr, ok := apperror.As(err)
		require.True(t, ok, "%v", err)
		require.Equal(t, usecase.ReasonSlotFull, appErr.ReasonOrDefault())

		full++
	}

	assert.Equal(t, 1, created, "one booking is created")
	assert.Equal(t, 1, full, "one request is refused BOOKING_SLOT_FULL")

	w.in(t, w.garageA, func(ctx context.Context) {
		held, err := w.repo.HeldIntervals(ctx, w.garageA, slot, slot.Add(time.Hour), time.Now(), "")
		require.NoError(t, err)
		require.Len(t, held, 2)

		bays := map[string]int{}
		for _, h := range held {
			bays[h.BayID]++
		}

		assert.Equal(t, map[string]int{lift1.ID: 1, lift2.ID: 1}, bays, "each lift holds one booking")
	})
}

// TestBookingsMadeBeforeTheFirstLiftCountAgainstTheLifts: three bookings of a
// lift job made before the garage had a lift hold no bay, yet they will need one.
// Creating the first lift does not make room for a fourth: the new booking is
// refused BOOKING_SLOT_FULL, overbook included, until the garage has more lifts
// than there are waiting bookings.
func TestBookingsMadeBeforeTheFirstLiftCountAgainstTheLifts(t *testing.T) {
	t.Parallel()

	w := newWorld(t)

	garages := mocks.NewMockBookingGarageReader(t)
	garages.EXPECT().Timezone(mock.Anything, w.garageA).Return("Asia/Ho_Chi_Minh", nil)

	audit := mocks.NewMockBookingAuditLogger(t)
	audit.EXPECT().Record(mock.Anything, mock.Anything).Return(nil)

	uc := usecase.New(usecase.Deps{
		Repo: w.repo, Garages: garages, Audit: audit, Jobs: liftJobs{}, Events: fakeEvents{},
		Customers: fakeCustomers{customer: usecase.CustomerView{ID: w.customer, Name: "An", Active: true}},
	})

	hcm := time.FixedZone("ICT", 7*3600)
	tomorrow := time.Now().In(hcm).AddDate(0, 0, 2)
	slot := time.Date(tomorrow.Year(), tomorrow.Month(), tomorrow.Day(), 10, 0, 0, 0, hcm)

	hours := domain.WorkingHours{}
	for _, d := range []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday, time.Sunday} {
		hours[d] = []domain.TimeRange{{Start: 480, End: 720}}
	}

	s := domain.DefaultSettings(w.garageA)
	s.WorkingHours = hours

	w.in(t, w.garageA, func(ctx context.Context) { require.NoError(t, w.repo.SaveSettings(ctx, s)) })

	for range 3 {
		w.save(t, w.newBooking(t, w.garageA, domain.StatusConfirmed, slot)) // no bay: there was none
	}

	create := func(overbook bool) error {
		return w.try(t, w.garageA, func(ctx context.Context) error {
			_, err := uc.Create(ctx, usecase.CreateRequest{
				GarageID: w.garageA, ActorID: w.owner, CustomerID: w.customer, VehicleID: w.vehicle, JobIDs: []string{uuid.NewString()},
				StartsAt: slot, Overbook: overbook,
			})

			return err
		})
	}

	requireFull := func(err error) {
		t.Helper()

		appErr, ok := apperror.As(err)
		require.True(t, ok, "%v", err)
		require.Equal(t, usecase.ReasonSlotFull, appErr.ReasonOrDefault())
	}

	w.newBay(t, w.garageA, "Lift 1", baytype.Lift, 1)

	requireFull(create(false))
	requireFull(create(true))

	w.newBay(t, w.garageA, "Lift 2", baytype.Lift, 2)
	w.newBay(t, w.garageA, "Lift 3", baytype.Lift, 3)

	requireFull(create(false))

	w.newBay(t, w.garageA, "Lift 4", baytype.Lift, 4)

	require.NoError(t, create(false), "four lifts for four bookings")
}

// TestADeactivatedBayIsNotPlacedOn: a bay cannot be deactivated under a booking
// being placed (the shared lock) and is gone from the active bays after.
func TestADeactivatedBayIsNotPlacedOn(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	bay := w.newBay(t, w.garageA, "Lift 1", baytype.Lift, 1)

	w.in(t, w.garageA, func(ctx context.Context) {
		bay.IsActive = false
		require.NoError(t, w.repo.SaveBay(ctx, bay))

		active, err := w.repo.ActiveBays(ctx, w.garageA, true)
		require.NoError(t, err)
		assert.Empty(t, active)
	})
}

// TestAConvertedBookingKeepsItsBay: a booking converted to a repair order still
// holds its bay (heldStatuses), so the bay can be neither deactivated nor given
// another type while it is in the future (BAY_IN_USE); once the booking has ended
// it can.
func TestAConvertedBookingKeepsItsBay(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	bay := w.newBay(t, w.garageA, "Lift 1", baytype.Lift, 1)

	audit := mocks.NewMockBookingAuditLogger(t)
	audit.EXPECT().Record(mock.Anything, mock.Anything).Return(nil).Maybe()

	uc := usecase.New(usecase.Deps{Repo: w.repo, Audit: audit, Jobs: fakeJobs{}, Events: fakeEvents{}})

	converted := w.newBooking(t, w.garageA, domain.StatusConverted, time.Now().Add(48*time.Hour).Truncate(time.Hour))
	converted.BayID, converted.ConvertedToType, converted.ConvertedToID = &bay.ID, new("repair_order"), new(uuid.NewString())
	w.save(t, converted)

	update := func(fields usecase.BayFields) error {
		return w.try(t, w.garageA, func(ctx context.Context) error {
			_, err := uc.UpdateBay(ctx, usecase.UpdateBayRequest{GarageID: w.garageA, BayID: bay.ID, ActorID: w.owner, Fields: fields})

			return err
		})
	}

	for name, fields := range map[string]usecase.BayFields{
		"deactivate":  {IsActive: new(false)},
		"change type": {Type: new(baytype.Wash)},
	} {
		err := update(fields)
		appErr, ok := apperror.As(err)
		require.True(t, ok, "%s: %v", name, err)
		assert.Equal(t, usecase.ReasonBayInUse, appErr.ReasonOrDefault(), name)
		assert.Equal(t, []apperror.FieldViolation{{Field: "bookingIds", Issue: converted.ID}}, appErr.Details, name)
	}

	// Once it has ended nothing holds the bay.
	_, err := w.pg.Admin.ExecContext(t.Context(),
		`UPDATE bookings SET starts_at = now() - interval '3 hours', ends_at = now() - interval '2 hours' WHERE id = $1`, converted.ID)
	require.NoError(t, err)
	require.NoError(t, update(usecase.BayFields{IsActive: new(false)}))
}
