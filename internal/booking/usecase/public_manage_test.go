package usecase_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/internal/booking/usecase"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

// verifiedAt is a verified booking of the visitor starting at start.
func verifiedAt(status domain.Status, start time.Time) *domain.Booking {
	b := pending()
	b.Status, b.HoldExpiresAt = status, nil
	b.StartsAt, b.EndsAt = start, start.Add(time.Hour)

	if status == domain.StatusConfirmed {
		confirmed := now.Add(-48 * time.Hour)
		b.ConfirmedAt = &confirmed
	}

	return b
}

// manageToken opens the booking of bookingID.
func manageToken(t *testing.T) string {
	t.Helper()

	token, err := domain.ManageToken(manageKey, bookingID)
	require.NoError(t, err)

	return token
}

// movable expects the lookups of a manage token, up to the locks of a move: the
// booking is read first, then again under the locks of the contact and the days.
func (e *publicEnv) movable(settings domain.Settings, first, locked *domain.Booking) {
	e.bookingGarage()
	e.pageOpen(settings)
	e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(first, nil)
	// Not read at all when a lock fails.
	e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(locked, nil).Maybe()
}

// freeSlot expects the check of the slot a customer moves to, with taken places
// held by others.
func (e *publicEnv) freeSlot(start time.Time, taken int) {
	e.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil)
	e.Repo.EXPECT().HeldIntervals(mock.Anything, garageID, is(start), is(start.Add(time.Hour)), is(now), bookingID).Return(held(taken), nil)
}

func TestPublicRescheduleByTheCustomer(t *testing.T) {
	t.Parallel()

	token := manageToken(t)

	for name, tc := range map[string]struct {
		from        domain.Status
		autoConfirm bool
		want        domain.Status
	}{
		"a confirmed booking goes back to requested (D9)":        {domain.StatusConfirmed, false, domain.StatusRequested},
		"a confirmed booking stays confirmed under auto-confirm": {domain.StatusConfirmed, true, domain.StatusConfirmed},
		"a requested booking stays requested":                    {domain.StatusRequested, true, domain.StatusRequested},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			public, _, e := newPublic(t)
			settings := openSettings()
			settings.AutoConfirm = tc.autoConfirm

			start := at(2, 14, 30)
			reminded := now.Add(-time.Hour)
			booked := verifiedAt(tc.from, at(1, 10, 0))
			booked.ReminderSentAt = &reminded

			e.movable(settings, verifiedAt(tc.from, at(1, 10, 0)), booked)

			contact := e.Repo.EXPECT().LockContact(mock.Anything, hashOf("visitor@example.test")).Return(nil).Once()
			first := e.Repo.EXPECT().LockDay(mock.Anything, garageID, is(at(1, 0, 0))).Return(nil).Once().NotBefore(contact)
			e.Repo.EXPECT().LockDay(mock.Anything, garageID, is(at(2, 0, 0))).Return(nil).Once().NotBefore(first)
			e.freeSlot(start, 1)

			var saved *domain.Booking

			e.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Run(func(_ context.Context, b *domain.Booking) { saved = b }).Return(nil)

			var event map[string]any

			e.Events.EXPECT().Publish(mock.Anything, usecase.EventRescheduled, garageID, "", mock.Anything).
				RunAndReturn(func(_ context.Context, _, _, _ string, p any) error { event = payload(t, p); return nil }).Once()
			e.expectView(0)

			got, err := public.Reschedule(t.Context(), token, start)
			require.NoError(t, err)

			assert.Equal(t, tc.want, got.Status)
			assert.True(t, got.StartsAt.Equal(start))
			assert.True(t, got.CanChange)

			require.NotNil(t, saved)
			assert.Equal(t, tc.want, saved.Status)
			assert.NotNil(t, saved.RescheduledAt, "the move is recorded (D27)")
			assert.Nil(t, saved.ReminderSentAt, "the reminder is decided again for the new time")

			assert.Equal(t, map[string]any{
				"booking_id": bookingID, "garage_id": garageID, "status": string(tc.want), "changed_by": "customer",
				"bay_changed": false, "technician_changed": false, "previous_starts_at": at(1, 10, 0).UTC().Format(time.RFC3339), "starts_at": start.UTC().Format(time.RFC3339),
				"ends_at": start.Add(time.Hour).UTC().Format(time.RFC3339),
			}, event, "no booking.requested is published, and no personal data (D9, D30)")
		})
	}
}

func TestPublicRescheduleAfterTwoNoShowsNeedsStaffAgain(t *testing.T) {
	t.Parallel()

	for noShows, want := range map[int]domain.Status{1: domain.StatusConfirmed, 2: domain.StatusRequested} {
		public, _, e := newPublic(t)
		settings := openSettings()
		settings.AutoConfirm, settings.ManualAfterNoShows = true, true

		start := at(2, 14, 30)
		e.movable(settings, verifiedAt(domain.StatusConfirmed, at(1, 10, 0)), verifiedAt(domain.StatusConfirmed, at(1, 10, 0)))
		e.Repo.EXPECT().LockContact(mock.Anything, mock.Anything).Return(nil)
		e.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
		e.freeSlot(start, 0)
		e.Repo.EXPECT().CountNoShows(mock.Anything, garageID, hashOf("visitor@example.test")).Return(noShows, nil)
		e.Repo.EXPECT().SaveBooking(mock.Anything, mock.MatchedBy(func(b *domain.Booking) bool { return b.Status == want })).Return(nil)
		e.Events.EXPECT().Publish(mock.Anything, usecase.EventRescheduled, garageID, "", mock.Anything).Return(nil)
		e.expectView(0)

		got, err := public.Reschedule(t.Context(), manageToken(t), start)
		require.NoError(t, err)
		assert.Equal(t, want, got.Status, "%d no-shows", noShows)
	}
}

func TestPublicRescheduleChecksTheCustomer(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		customer usecase.CustomerView
		err      error
		want     domain.Status
	}{
		"an active customer stays confirmed": {usecase.CustomerView{ID: customerID, Active: true}, nil, domain.StatusConfirmed},
		"a deactivated customer needs staff": {usecase.CustomerView{ID: customerID}, nil, domain.StatusRequested},
		"a deleted customer is not checked":  {usecase.CustomerView{}, domain.ErrCustomerNotFound, domain.StatusConfirmed},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			want := tc.want
			public, _, e := newPublic(t)
			settings := openSettings()
			settings.AutoConfirm = true

			start := at(2, 14, 30)
			customer := customerID
			stored, booked := verifiedAt(domain.StatusConfirmed, at(1, 10, 0)), verifiedAt(domain.StatusConfirmed, at(1, 10, 0))
			stored.CustomerID, booked.CustomerID = &customer, &customer
			e.movable(settings, stored, booked)
			e.Repo.EXPECT().LockContact(mock.Anything, mock.Anything).Return(nil)
			e.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
			e.freeSlot(start, 0)
			e.Customers.EXPECT().Customer(mock.Anything, garageID, customerID).Return(tc.customer, tc.err)
			e.Repo.EXPECT().SaveBooking(mock.Anything, mock.MatchedBy(func(b *domain.Booking) bool { return b.Status == want })).Return(nil)
			e.Events.EXPECT().Publish(mock.Anything, usecase.EventRescheduled, garageID, "", mock.Anything).Return(nil)
			e.expectView(0)

			got, err := public.Reschedule(t.Context(), manageToken(t), start)
			require.NoError(t, err)
			assert.Equal(t, want, got.Status, name)
		})
	}
}

func TestPublicRescheduleToTheSameStartChangesNothing(t *testing.T) {
	t.Parallel()

	public, _, e := newPublic(t)
	start := at(1, 10, 0)

	e.movable(openSettings(), verifiedAt(domain.StatusConfirmed, start), verifiedAt(domain.StatusConfirmed, start))
	e.Repo.EXPECT().LockContact(mock.Anything, mock.Anything).Return(nil)
	e.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil).Once()
	e.expectView(0)

	// No slot lookup, no SaveBooking and no event: the mocks fail the test if there
	// were any, and the lead time, which only a new start is bound by, is not asked.
	got, err := public.Reschedule(t.Context(), manageToken(t), start)
	require.NoError(t, err)
	assert.Equal(t, domain.StatusConfirmed, got.Status)
}

func TestPublicRescheduleRefusals(t *testing.T) {
	t.Parallel()

	token := manageToken(t)

	t.Run("a start that is no start of the customer's slot list", func(t *testing.T) {
		t.Parallel()

		for name, start := range map[string]time.Time{
			"inside the lead time":       at(0, 11, 0),
			"beyond the maximum advance": at(40, 10, 0),
			"between two starts":         at(2, 10, 15),
			"on a closed day":            at(4, 10, 0),
		} {
			public, _, e := newPublic(t)
			e.movable(openSettings(), verifiedAt(domain.StatusConfirmed, at(1, 10, 0)), verifiedAt(domain.StatusConfirmed, at(1, 10, 0)))
			e.Repo.EXPECT().LockContact(mock.Anything, mock.Anything).Return(nil)
			e.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
			e.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil)

			_, err := public.Reschedule(t.Context(), token, start)
			requireField(t, err, "startsAt")
			assert.NotEmpty(t, name)
		}
	})

	t.Run("a start is required", func(t *testing.T) {
		t.Parallel()

		public, _, _ := newPublic(t)

		_, err := public.Reschedule(t.Context(), token, time.Time{})
		requireField(t, err, "startsAt")
	})

	t.Run("a full slot lists the next free starts", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		start := at(2, 14, 30)
		e.movable(openSettings(), verifiedAt(domain.StatusConfirmed, at(1, 10, 0)), verifiedAt(domain.StatusConfirmed, at(1, 10, 0)))
		e.Repo.EXPECT().LockContact(mock.Anything, mock.Anything).Return(nil)
		e.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
		e.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil)
		e.Repo.EXPECT().HeldIntervals(mock.Anything, garageID, is(start), is(start.Add(time.Hour)), is(now), bookingID).Return(held(2), nil)
		e.Repo.EXPECT().HeldIntervals(mock.Anything, garageID, mock.Anything, mock.Anything, mock.Anything, bookingID).Return(nil, nil)

		_, err := public.Reschedule(t.Context(), token, start)
		requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonSlotFull)
	})
}

func TestPublicRescheduleRefusesWhatTheBookingIsIn(t *testing.T) {
	t.Parallel()

	token := manageToken(t)

	t.Run("the window has closed, and the answer carries the garage's phone", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.bookingGarage()
		e.pageOpen(openSettings())
		// 90 minutes before the start, with a window of 120.
		e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(verifiedAt(domain.StatusConfirmed, now.Add(90*time.Minute)), nil)

		_, err := public.Reschedule(t.Context(), token, at(2, 14, 30))
		requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonCancelWindowClosed)

		appErr := asApp(t, err)
		require.Len(t, appErr.Details, 1)
		assert.Equal(t, "garagePhone", appErr.Details[0].Field)
		assert.Equal(t, "0901234567", appErr.Details[0].Issue)
	})

	t.Run("the window closes while the request waits for the lock", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.movable(openSettings(), verifiedAt(domain.StatusConfirmed, at(1, 10, 0)), verifiedAt(domain.StatusCancelled, at(1, 10, 0)))
		e.Repo.EXPECT().LockContact(mock.Anything, mock.Anything).Return(nil)
		e.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)

		_, err := public.Reschedule(t.Context(), token, at(2, 14, 30))
		requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonInvalidTransition)
	})

	t.Run("a booking that is not open", func(t *testing.T) {
		t.Parallel()

		for _, status := range []domain.Status{
			domain.StatusArrived, domain.StatusRejected, domain.StatusCancelled, domain.StatusConverted, domain.StatusNoShow,
		} {
			public, _, e := newPublic(t)
			e.bookingGarage()
			e.pageOpen(openSettings())
			e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(verifiedAt(status, at(1, 10, 0)), nil)

			_, err := public.Reschedule(t.Context(), token, at(2, 14, 30))
			requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonInvalidTransition)
		}
	})

	t.Run("a forged token, an unknown booking and an unverified one are the same unknown page", func(t *testing.T) {
		t.Parallel()

		public, _, _ := newPublic(t)

		_, err := public.Reschedule(t.Context(), "forged", at(2, 14, 30))
		requireApp(t, err, apperror.CodeNotFound, usecase.ReasonPageNotFound)

		public, _, e := newPublic(t)
		e.bookingGarage()
		e.pageOpen(openSettings())
		e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(pending(), nil)

		_, err = public.Reschedule(t.Context(), token, at(2, 14, 30))
		requireApp(t, err, apperror.CodeNotFound, usecase.ReasonPageNotFound)
	})

	t.Run("a garage whose plan excludes booking answers as an unknown page (D36)", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		excluded := card()
		excluded.Bookable = false

		e.bookingGarage()
		e.Pages.EXPECT().Page(mock.Anything, garageID).Return(excluded, nil)
		e.Repo.EXPECT().GetSettings(mock.Anything, garageID).Return(openSettings(), nil)

		_, err := public.Reschedule(t.Context(), token, at(2, 14, 30))
		requireApp(t, err, apperror.CodeNotFound, usecase.ReasonPageNotFound)
	})
}

func TestPublicRescheduleFailures(t *testing.T) {
	t.Parallel()

	token := manageToken(t)
	start := at(2, 14, 30)

	for name, arrange := range map[string]func(e *publicEnv){
		"the contact lock": func(e *publicEnv) {
			e.Repo.EXPECT().LockContact(mock.Anything, mock.Anything).Return(errBoom)
		},
		"the day lock": func(e *publicEnv) {
			e.Repo.EXPECT().LockContact(mock.Anything, mock.Anything).Return(nil)
			e.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(errBoom)
		},
		"the save": func(e *publicEnv) {
			e.Repo.EXPECT().LockContact(mock.Anything, mock.Anything).Return(nil)
			e.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
			e.freeSlot(start, 0)
			e.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(errBoom)
		},
		"the event": func(e *publicEnv) {
			e.Repo.EXPECT().LockContact(mock.Anything, mock.Anything).Return(nil)
			e.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
			e.freeSlot(start, 0)
			e.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil)
			e.Events.EXPECT().Publish(mock.Anything, usecase.EventRescheduled, garageID, "", mock.Anything).Return(errBoom)
		},
		"the customer lookup": func(e *publicEnv) {
			e.Repo.EXPECT().LockContact(mock.Anything, mock.Anything).Return(nil)
			e.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
			e.freeSlot(start, 0)
			e.Customers.EXPECT().Customer(mock.Anything, garageID, customerID).Return(usecase.CustomerView{}, errBoom)
		},
		"the count of no-shows": func(e *publicEnv) {
			e.Repo.EXPECT().LockContact(mock.Anything, mock.Anything).Return(nil)
			e.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
			e.freeSlot(start, 0)
			e.Repo.EXPECT().CountNoShows(mock.Anything, garageID, mock.Anything).Return(0, errBoom)
		},
	} {
		public, _, e := newPublic(t)
		settings := openSettings()
		settings.AutoConfirm, settings.ManualAfterNoShows = true, name == "the count of no-shows"

		stored, booked := verifiedAt(domain.StatusConfirmed, at(1, 10, 0)), verifiedAt(domain.StatusConfirmed, at(1, 10, 0))

		if name == "the customer lookup" {
			customer := customerID
			stored.CustomerID, booked.CustomerID = &customer, &customer
		}

		e.movable(settings, stored, booked)
		arrange(e)

		_, err := public.Reschedule(t.Context(), token, start)
		requireApp(t, err, apperror.CodeInternal, "")
		require.Error(t, err, name)
	}
}

func TestPublicCancelByTheCustomer(t *testing.T) {
	t.Parallel()

	token := manageToken(t)

	for _, from := range []domain.Status{domain.StatusRequested, domain.StatusConfirmed} {
		public, _, e := newPublic(t)
		e.bookingGarage()
		e.pageOpen(openSettings())
		e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(verifiedAt(from, at(1, 10, 0)), nil)

		var saved *domain.Booking

		e.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Run(func(_ context.Context, b *domain.Booking) { saved = b }).Return(nil)

		var event map[string]any

		e.Events.EXPECT().Publish(mock.Anything, usecase.EventCancelled, garageID, "", mock.Anything).
			RunAndReturn(func(_ context.Context, _, _, _ string, p any) error { event = payload(t, p); return nil }).Once()
		e.expectView(0)

		got, err := public.Cancel(t.Context(), token, "  Change of plans ")
		require.NoError(t, err, from)
		assert.Equal(t, domain.StatusCancelled, got.Status)
		assert.True(t, got.ReadOnly)
		assert.False(t, got.CanChange)

		require.NotNil(t, saved)
		assert.Equal(t, "customer", *saved.CancelledBy)
		assert.Equal(t, "Change of plans", *saved.StatusReason)

		assert.Equal(t, map[string]any{
			"booking_id": bookingID, "garage_id": garageID, "status": "cancelled", "cancelled_by": "customer",
		}, event, "the reason stays out of the event (D30)")
	}
}

func TestPublicCancelRefusals(t *testing.T) {
	t.Parallel()

	token := manageToken(t)

	t.Run("a reason that is too long", func(t *testing.T) {
		t.Parallel()

		public, _, _ := newPublic(t)

		_, err := public.Cancel(t.Context(), token, string(make([]byte, 501)))
		requireField(t, err, "reason")
	})

	t.Run("after the window, with the garage's phone", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		e.bookingGarage()
		e.pageOpen(openSettings())
		e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(verifiedAt(domain.StatusConfirmed, now.Add(90*time.Minute)), nil)

		_, err := public.Cancel(t.Context(), token, "")
		requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonCancelWindowClosed)
		assert.Equal(t, "0901234567", asApp(t, err).Details[0].Issue)
	})

	t.Run("a garage with no phone has no detail to give", func(t *testing.T) {
		t.Parallel()

		public, _, e := newPublic(t)
		noPhone := card()
		noPhone.Phone = ""

		e.bookingGarage()
		e.Pages.EXPECT().Page(mock.Anything, garageID).Return(noPhone, nil)
		e.Repo.EXPECT().GetSettings(mock.Anything, garageID).Return(openSettings(), nil)
		e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(verifiedAt(domain.StatusConfirmed, now.Add(time.Hour)), nil)

		_, err := public.Cancel(t.Context(), token, "")
		requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonCancelWindowClosed)
		assert.Empty(t, asApp(t, err).Details)
	})

	t.Run("a booking that is not open", func(t *testing.T) {
		t.Parallel()

		for _, status := range []domain.Status{domain.StatusArrived, domain.StatusCancelled, domain.StatusRejected} {
			public, _, e := newPublic(t)
			e.bookingGarage()
			e.pageOpen(openSettings())
			e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(verifiedAt(status, at(1, 10, 0)), nil)

			_, err := public.Cancel(t.Context(), token, "")
			requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonInvalidTransition)
		}
	})

	t.Run("a forged token", func(t *testing.T) {
		t.Parallel()

		public, _, _ := newPublic(t)

		_, err := public.Cancel(t.Context(), "forged", "")
		requireApp(t, err, apperror.CodeNotFound, usecase.ReasonPageNotFound)
	})

	t.Run("failures", func(t *testing.T) {
		t.Parallel()

		for name, arrange := range map[string]func(e *publicEnv){
			"the save": func(e *publicEnv) { e.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(errBoom) },
			"the event": func(e *publicEnv) {
				e.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil)
				e.Events.EXPECT().Publish(mock.Anything, usecase.EventCancelled, garageID, "", mock.Anything).Return(errBoom)
			},
		} {
			public, _, e := newPublic(t)
			e.bookingGarage()
			e.pageOpen(openSettings())
			e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(verifiedAt(domain.StatusConfirmed, at(1, 10, 0)), nil)
			arrange(e)

			_, err := public.Cancel(t.Context(), token, "")
			requireApp(t, err, apperror.CodeInternal, "")
			require.Error(t, err, name)
		}
	})
}

func TestTheManagePageSaysWhetherTheCustomerCanStillChange(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		status domain.Status
		start  time.Time
		want   bool
	}{
		"open and before the window": {domain.StatusConfirmed, at(1, 10, 0), true},
		"inside the window":          {domain.StatusConfirmed, now.Add(time.Hour), false},
		"arrived":                    {domain.StatusArrived, at(1, 10, 0), false},
	} {
		public, _, e := newPublic(t)
		e.bookingGarage()
		e.pageOpen(openSettings())
		e.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(verifiedAt(tc.status, tc.start), nil)
		e.expectView(0)

		got, err := public.Get(t.Context(), manageToken(t))
		require.NoError(t, err, name)
		assert.Equal(t, tc.want, got.CanChange, name)
	}
}
