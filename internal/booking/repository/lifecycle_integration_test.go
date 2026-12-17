//go:build integration

package repository_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/internal/booking/usecase"
	"github.com/viettechno/vietgara-backend/internal/mocks"
	"github.com/viettechno/vietgara-backend/internal/platform/access"
	platformdb "github.com/viettechno/vietgara-backend/internal/platform/db"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

func TestFindBookingByDocumentIsPerGarage(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	quote := uuid.NewString()

	b := w.newBooking(t, w.garageA, domain.StatusConverted, inDays(2))
	b.ConvertedToType, b.ConvertedToID = new(domain.DocumentQuote), &quote
	w.save(t, b)

	w.in(t, w.garageA, func(ctx context.Context) {
		got, err := w.repo.FindBookingByDocument(ctx, w.garageA, domain.DocumentQuote, quote)
		require.NoError(t, err)
		assert.Equal(t, b.ID, got.ID)

		_, err = w.repo.FindBookingByDocument(ctx, w.garageA, domain.DocumentRepairOrder, quote)
		require.ErrorIs(t, err, domain.ErrBookingNotFound, "the type is part of the key")
	})

	w.in(t, w.garageB, func(ctx context.Context) {
		_, err := w.repo.FindBookingByDocument(ctx, w.garageB, domain.DocumentQuote, quote)
		require.ErrorIs(t, err, domain.ErrBookingNotFound)

		_, err = w.repo.FindBookingByDocument(ctx, w.garageA, domain.DocumentQuote, quote)
		require.ErrorIs(t, err, domain.ErrBookingNotFound, "row-level security hides another garage's booking")
	})
}

// TestTheReminderSelection pins what the reminder job reads (FR-BKG-06, D13,
// D27): the definer function names the garages with a confirmed, not yet
// reminded booking within 24 hours, the garage's own query lists them, and
// Booking.ReminderDue leaves out the ones just confirmed or moved.
func TestTheReminderSelection(t *testing.T) {
	t.Parallel()

	w := newWorld(t)
	now := time.Now()

	booking := func(garage string, status domain.Status, startsIn, confirmedAgo time.Duration) *domain.Booking {
		b := w.newBooking(t, garage, status, now.Add(startsIn))
		confirmed := now.Add(-confirmedAgo)
		b.ConfirmedAt = &confirmed

		return b
	}

	due := booking(w.garageA, domain.StatusConfirmed, 20*time.Hour, 72*time.Hour)
	justConfirmed := booking(w.garageA, domain.StatusConfirmed, 20*time.Hour, 2*time.Hour)
	moved := booking(w.garageA, domain.StatusConfirmed, 20*time.Hour, 72*time.Hour)
	movedAt := now.Add(-time.Hour)
	moved.RescheduledAt = &movedAt
	reminded := booking(w.garageA, domain.StatusConfirmed, 10*time.Hour, 72*time.Hour)
	sent := now.Add(-time.Hour)
	reminded.ReminderSentAt = &sent
	tooFar := booking(w.garageA, domain.StatusConfirmed, 30*time.Hour, 72*time.Hour)
	past := booking(w.garageA, domain.StatusConfirmed, -time.Hour, 72*time.Hour)
	requested := booking(w.garageA, domain.StatusRequested, 20*time.Hour, 72*time.Hour)

	for _, b := range []*domain.Booking{due, justConfirmed, moved, reminded, tooFar, past, requested} {
		w.save(t, b)
	}

	// Garage B has nothing to remind yet.
	garages, err := w.repo.ReminderGarages(t.Context(), now)
	require.NoError(t, err)
	assert.Equal(t, []string{w.garageA}, garages, "across garages, with no tenant in scope, ids only")

	var candidates []*domain.Booking

	w.in(t, w.garageA, func(ctx context.Context) {
		var err error

		candidates, err = w.repo.ListReminderCandidates(ctx, w.garageA, now)
		require.NoError(t, err)
	})

	var ids, reminded2 []string

	for _, b := range candidates {
		ids = append(ids, b.ID)

		if b.ReminderDue(now) {
			reminded2 = append(reminded2, b.ID)
		}
	}

	assert.ElementsMatch(t, []string{due.ID, justConfirmed.ID, moved.ID}, ids,
		"confirmed, starting within 24 hours, not reminded: not a requested, a reminded, a far or a past one")
	assert.Equal(t, []string{due.ID}, reminded2, "D13 and D27 leave out the booking just confirmed and the one just moved")

	// Garage B gets one: it is listed too, and its rows stay its own.
	other := booking(w.garageB, domain.StatusConfirmed, 5*time.Hour, 72*time.Hour)
	w.save(t, other)

	garages, err = w.repo.ReminderGarages(t.Context(), now)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{w.garageA, w.garageB}, garages)

	w.in(t, w.garageB, func(ctx context.Context) {
		got, err := w.repo.ListReminderCandidates(ctx, w.garageB, now)
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, other.ID, got[0].ID)

		ok, err := w.repo.MarkReminded(ctx, w.garageB, due.ID, now)
		require.NoError(t, err)
		assert.False(t, ok, "another garage's booking is not reached")
	})

	// A reminder is marked once.
	w.in(t, w.garageA, func(ctx context.Context) {
		ok, err := w.repo.MarkReminded(ctx, w.garageA, due.ID, now)
		require.NoError(t, err)
		assert.True(t, ok)

		ok, err = w.repo.MarkReminded(ctx, w.garageA, due.ID, now)
		require.NoError(t, err)
		assert.False(t, ok, "the second mark finds it reminded already")

		ok, err = w.repo.MarkReminded(ctx, w.garageA, requested.ID, now)
		require.NoError(t, err)
		assert.False(t, ok, "only a confirmed booking takes a reminder")

		got, err := w.repo.FindBooking(ctx, w.garageA, due.ID, false)
		require.NoError(t, err)
		require.NotNil(t, got.ReminderSentAt)
		assert.WithinDuration(t, now, *got.ReminderSentAt, time.Second)
	})

	garages, err = w.repo.ReminderGarages(t.Context(), now)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{w.garageA, w.garageB}, garages, "garage A still has candidates the rule leaves out")

	// The lock of a reminder: a second instance sees it taken.
	var second bool

	require.NoError(t, w.tx.WithTransaction(t.Context(), platformdb.Scope{}, func(ctx context.Context) error {
		got, err := w.repo.TryLockJob(ctx, "booking-reminder:"+other.ID)
		require.NoError(t, err)
		assert.True(t, got)

		return w.tx.WithTransaction(platformdb.Detached(ctx), platformdb.Scope{}, func(ctx context.Context) error {
			second, err = w.repo.TryLockJob(ctx, "booking-reminder:"+other.ID)

			return err
		})
	}))
	assert.False(t, second, "an advisory lock per booking: a second instance skips it")
}

// TestTwoConversionsOfOneBookingGiveOneDocument is the row lock of FR-BKG-07: two
// requests convert the same booking at the same moment; one creates the document
// and the other is refused BOOKING_ALREADY_CONVERTED, with no second document.
func TestTwoConversionsOfOneBookingGiveOneDocument(t *testing.T) {
	t.Parallel()

	w := newWorld(t)

	garages := mocks.NewMockBookingGarageReader(t)
	garages.EXPECT().Timezone(mock.Anything, w.garageA).Return("Asia/Ho_Chi_Minh", nil).Maybe()

	audit := mocks.NewMockBookingAuditLogger(t)
	audit.EXPECT().Record(mock.Anything, mock.Anything).Return(nil).Maybe()

	visits := mocks.NewMockBookingVisitStatusReader(t)
	visits.EXPECT().Visits(mock.Anything, w.garageA, mock.Anything).Return(nil, nil).Maybe()

	var documents atomic.Int32

	docs := mocks.NewMockBookingDocumentCreator(t)
	docs.EXPECT().Create(mock.Anything, mock.Anything).RunAndReturn(func(context.Context, usecase.DocumentRequest) (string, error) {
		documents.Add(1)

		// Slow enough that the second request is certainly waiting on the row lock.
		time.Sleep(200 * time.Millisecond)

		return uuid.NewString(), nil
	}).Maybe()

	uc := usecase.New(usecase.Deps{
		Repo: w.repo, Garages: garages, Audit: audit, Jobs: fakeJobs{}, Events: fakeEvents{}, Documents: docs, Visits: visits,
		Customers: fakeCustomers{customer: usecase.CustomerView{ID: w.customer, Name: "An", Active: true}},
	})

	b := w.newBooking(t, w.garageA, domain.StatusConfirmed, inDays(2))
	w.save(t, b)

	convert := func() error {
		return w.tx.WithTransaction(t.Context(), platformdb.Scope{UserID: w.owner, GarageID: w.garageA}, func(ctx context.Context) error {
			ctx = access.WithAccess(ctx, &access.Access{GarageID: w.garageA, UserID: w.owner, Owner: true, Active: true})
			_, err := uc.Convert(ctx, usecase.ConvertRequest{
				GarageID: w.garageA, BookingID: b.ID, ActorID: w.owner, Target: domain.DocumentRepairOrder,
			})

			return err
		})
	}

	results := make(chan error, 2)

	var wg sync.WaitGroup

	start := make(chan struct{})

	for range 2 {
		wg.Go(func() {
			<-start

			results <- convert()
		})
	}

	close(start)
	wg.Wait()
	close(results)

	var converted, refused int

	for err := range results {
		if err == nil {
			converted++

			continue
		}

		appErr, ok := apperror.As(err)
		require.True(t, ok, "%v", err)
		require.Equal(t, usecase.ReasonAlreadyConverted, appErr.ReasonOrDefault())

		refused++
	}

	assert.Equal(t, 1, converted)
	assert.Equal(t, 1, refused)
	assert.EqualValues(t, 1, documents.Load(), "the document is created once")

	w.in(t, w.garageA, func(ctx context.Context) {
		got, err := w.repo.FindBooking(ctx, w.garageA, b.ID, false)
		require.NoError(t, err)
		assert.Equal(t, domain.StatusConverted, got.Status)
		require.NotNil(t, got.ArrivedAt, "converting from confirmed sets arrived_at (D8)")
		assert.Equal(t, domain.DocumentRepairOrder, *got.ConvertedToType)
		assert.NotEmpty(t, *got.ConvertedToID)
	})
}

// TestARefusedDocumentRollsTheConversionBack: when the document cannot be created
// (the plan's daily limit), the request fails as a whole and the booking is as it
// was: confirmed, with no link and no arrival.
func TestARefusedDocumentRollsTheConversionBack(t *testing.T) {
	t.Parallel()

	w := newWorld(t)

	garages := mocks.NewMockBookingGarageReader(t)
	garages.EXPECT().Timezone(mock.Anything, w.garageA).Return("Asia/Ho_Chi_Minh", nil).Maybe()

	audit := mocks.NewMockBookingAuditLogger(t)
	docs := mocks.NewMockBookingDocumentCreator(t)
	docs.EXPECT().Create(mock.Anything, mock.Anything).Return("", apperror.New(apperror.CodeResourceExhausted, "limit").WithReason("PLAN_LIMIT_REACHED"))

	uc := usecase.New(usecase.Deps{
		Repo: w.repo, Garages: garages, Audit: audit, Jobs: fakeJobs{}, Events: fakeEvents{}, Documents: docs,
		Visits:    mocks.NewMockBookingVisitStatusReader(t),
		Customers: fakeCustomers{customer: usecase.CustomerView{ID: w.customer, Name: "An", Active: true}},
	})

	b := w.newBooking(t, w.garageA, domain.StatusArrived, inDays(2))
	w.save(t, b)

	err := w.tx.WithTransaction(t.Context(), platformdb.Scope{UserID: w.owner, GarageID: w.garageA}, func(ctx context.Context) error {
		ctx = access.WithAccess(ctx, &access.Access{GarageID: w.garageA, UserID: w.owner, Owner: true, Active: true})
		_, err := uc.Convert(ctx, usecase.ConvertRequest{GarageID: w.garageA, BookingID: b.ID, ActorID: w.owner, Target: domain.DocumentQuote})

		return err
	})
	require.Error(t, err)

	w.in(t, w.garageA, func(ctx context.Context) {
		got, err := w.repo.FindBooking(ctx, w.garageA, b.ID, false)
		require.NoError(t, err)
		assert.Equal(t, domain.StatusArrived, got.Status)
		assert.Nil(t, got.ConvertedToID)
	})
}
