package usecase_test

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
	platformdb "github.com/viettechno/vietgara-backend/internal/platform/db"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
	"github.com/viettechno/vietgara-backend/pkg/baytype"
)

const (
	liftA      = "a0000000-0000-0000-0000-00000000000a"
	liftB      = "b0000000-0000-0000-0000-00000000000b"
	boothID    = "c0000000-0000-0000-0000-00000000000c"
	techID     = "d0000000-0000-0000-0000-00000000000d"
	otherTech  = "e0000000-0000-0000-0000-00000000000e"
	otherBook  = "f0000000-0000-0000-0000-00000000000f"
	otherBook2 = "f0000000-0000-0000-0000-000000000010"
)

// garageBays are two lifts and a paint booth, the lifts first by sort order.
func garageBays() []domain.Bay {
	return []domain.Bay{
		{ID: liftA, GarageID: garageID, Name: "Lift 1", Type: baytype.Lift, IsActive: true},
		{ID: liftB, GarageID: garageID, Name: "Lift 2", Type: baytype.Lift, IsActive: true},
		{ID: boothID, GarageID: garageID, Name: "Booth", Type: baytype.PaintBooth, IsActive: true},
	}
}

// liftJob is a job of two hours that needs a lift.
func liftJob() usecase.JobView {
	return usecase.JobView{ID: jobID, Name: "Brakes", DurationMinutes: 120, BayType: baytype.Lift}
}

// needsOf is what the catalogue says of the jobs: their duration and bay type.
func needsOf(jobs ...usecase.JobView) []usecase.JobNeedView {
	out := make([]usecase.JobNeedView, len(jobs))
	for i, j := range jobs {
		out[i] = usecase.JobNeedView{ID: j.ID, DurationMinutes: j.DurationMinutes, BayType: j.BayType}
	}

	return out
}

// resourceShop is the garage with its bays and the job: bookings hold a lift for
// two hours.
func resourceShop(t *testing.T, job usecase.JobView, bays ...domain.Bay) (*usecase.UseCase, *deps) {
	t.Helper()

	uc, d := newUseCase(t)
	d.bays = bays
	d.Jobs.EXPECT().Needs(mock.Anything, garageID, []string{jobID}).Return(needsOf(job), nil).Maybe()
	d.timezone(zoneName)
	d.settings(shop())
	d.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil).Maybe()

	return uc, d
}

// holding says which bookings hold the places in the day: they are returned for
// any interval the use case asks about.
func (d *deps) holding(held ...domain.Held) {
	d.Repo.EXPECT().HeldIntervals(mock.Anything, garageID, mock.Anything, mock.Anything, mock.Anything, mock.Anything).
		RunAndReturn(func(_ context.Context, _ string, from, to, _ time.Time, exclude string) ([]domain.Held, error) {
			var out []domain.Held

			for _, h := range held {
				if h.ID != exclude && h.Overlaps(from, to) {
					out = append(out, h)
				}
			}

			return out, nil
		}).Maybe()
}

// busy is a booking of the bay (and technician) from 10:00 to 12:00 tomorrow.
func busy(id, bayID, technicianID string) domain.Held {
	return domain.Held{ID: id, StartsAt: at(1, 10, 0), EndsAt: at(1, 12, 0), BayID: bayID, TechnicianID: technicianID}
}

// created expects the creation of a booking and captures it.
func (d *deps) created(t *testing.T) **domain.Booking {
	t.Helper()

	var got *domain.Booking

	d.Jobs.EXPECT().CheckActive(mock.Anything, garageID, []string{jobID}).Return(nil).Maybe()
	d.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil).Maybe()
	d.Customers.EXPECT().Vehicle(mock.Anything, garageID, vehicleID).Return(vios(), nil).Maybe()
	d.Customers.EXPECT().Customer(mock.Anything, garageID, customerID).Return(an(), nil).Maybe()
	d.Repo.EXPECT().CreateBooking(mock.Anything, mock.Anything).
		RunAndReturn(func(_ context.Context, b *domain.Booking) error { got = b; return nil }).Maybe()
	d.Audit.EXPECT().Record(mock.Anything, mock.Anything).Return(nil).Maybe()

	return &got
}

func TestCreateHoldsTheFirstFreeBayOfTheNeededType(t *testing.T) {
	t.Parallel()

	uc, d := resourceShop(t, liftJob(), garageBays()...)
	got := d.created(t)
	d.holding(busy(otherBook, liftA, ""))

	view, err := uc.Create(t.Context(), createRequest())
	require.NoError(t, err)
	require.NotNil(t, (*got).BayID)
	assert.Equal(t, liftB, *(*got).BayID, "the first lift is busy: the second is taken")
	assert.Nil(t, (*got).TechnicianID)
	assert.True(t, view.EndsAt.Equal(at(1, 12, 0)), "the booking lasts as long as its job")
}

func TestCreateOfALongJobFillsTheBayForItsWholeDuration(t *testing.T) {
	t.Parallel()

	// The lift is busy from 11:00: a two-hour job at 10:00 would clash with it.
	uc, d := resourceShop(t, liftJob(), garageBays()[0], garageBays()[2])
	d.created(t)
	d.holding(domain.Held{ID: otherBook, StartsAt: at(1, 11, 0), EndsAt: at(1, 12, 0), BayID: liftA})

	_, err := uc.Create(t.Context(), createRequest())
	requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonSlotFull)
	assert.NotEmpty(t, asApp(t, err).Details, "the next free starts")
}

func TestCreateWithEveryBayBusyIsSlotFull(t *testing.T) {
	t.Parallel()

	uc, d := resourceShop(t, liftJob(), garageBays()...)
	d.created(t)
	d.holding(busy(otherBook, liftA, ""), busy(otherBook2, liftB, ""))

	_, err := uc.Create(t.Context(), createRequest())
	requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonSlotFull)

	var starts []string

	for _, detail := range asApp(t, err).Details {
		assert.Equal(t, "nextFreeStarts", detail.Field)

		starts = append(starts, detail.Issue)
	}

	assert.Contains(t, starts, at(1, 13, 30).UTC().Format(time.RFC3339), "a start after the busy one")
	assert.NotContains(t, starts, at(1, 10, 0).UTC().Format(time.RFC3339))
}

// unplaced is a booking of the job from 10:00 to 12:00 tomorrow that holds no bay:
// made before the garage had one.
func unplaced(id string) domain.Held {
	return domain.Held{ID: id, StartsAt: at(1, 10, 0), EndsAt: at(1, 12, 0), JobIDs: []string{jobID}}
}

func TestBookingsThatNeedALiftAndHoldNoneCountAgainstTheLifts(t *testing.T) {
	t.Parallel()

	// Three bookings of a lift job, made before the garage's first lift.
	uc, d := resourceShop(t, liftJob(), garageBays()[0])
	d.created(t)
	d.holding(unplaced(otherBook), unplaced(otherBook2), unplaced("f0000000-0000-0000-0000-000000000011"))

	_, err := uc.Create(t.Context(), createRequest())
	requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonSlotFull)

	var starts []string

	for _, detail := range asApp(t, err).Details {
		starts = append(starts, detail.Issue)
	}

	assert.NotContains(t, starts, at(1, 10, 0).UTC().Format(time.RFC3339))
	assert.Contains(t, starts, at(1, 13, 30).UTC().Format(time.RFC3339), "after them")
}

func TestOverbookDoesNotTakeTheBayOfABookingThatNeedsOne(t *testing.T) {
	t.Parallel()

	uc, d := resourceShop(t, liftJob(), garageBays()[0])
	d.created(t)
	d.holding(unplaced(otherBook))

	req := createRequest()
	req.Overbook = true

	_, err := uc.Create(t.Context(), req)
	requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonSlotFull)
}

func TestABookingOfALiftJobTakesTheLiftTheWaitingOnesLeave(t *testing.T) {
	t.Parallel()

	uc, d := resourceShop(t, liftJob(), garageBays()[:2]...)
	got := d.created(t)
	d.holding(unplaced(otherBook))

	_, err := uc.Create(t.Context(), createRequest())
	require.NoError(t, err)
	require.NotNil(t, (*got).BayID)
	assert.Equal(t, liftA, *(*got).BayID, "two lifts, one of them for the booking that waits")
}

func TestBookingsThatNeedNoBayCountAgainstTheCapacity(t *testing.T) {
	t.Parallel()

	// A job with no bay type: its bookings hold no bay and use no lift.
	uc, d := resourceShop(t, usecase.JobView{ID: jobID, DurationMinutes: 120}, garageBays()[0])
	d.created(t)
	d.holding(unplaced(otherBook))

	_, err := uc.Create(t.Context(), createRequest())
	require.NoError(t, err, "the capacity per slot of the shop has room")
}

func TestOverbookNeverDoublesABay(t *testing.T) {
	t.Parallel()

	uc, d := resourceShop(t, liftJob(), garageBays()...)
	d.created(t)
	d.holding(busy(otherBook, liftA, ""), busy(otherBook2, liftB, ""))

	req := createRequest()
	req.Overbook = true

	_, err := uc.Create(t.Context(), req)
	requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonSlotFull)
}

func TestCreateNamingABay(t *testing.T) {
	t.Parallel()

	t.Run("a free bay of the type", func(t *testing.T) {
		t.Parallel()

		uc, d := resourceShop(t, liftJob(), garageBays()...)
		got := d.created(t)
		d.holding(busy(otherBook, liftA, ""))

		req := createRequest()
		req.BayID = new(liftB)

		_, err := uc.Create(t.Context(), req)
		require.NoError(t, err)
		assert.Equal(t, liftB, *(*got).BayID)
	})

	t.Run("a busy bay names the booking in the way", func(t *testing.T) {
		t.Parallel()

		uc, d := resourceShop(t, liftJob(), garageBays()...)
		d.created(t)
		d.holding(busy(otherBook, liftA, ""))

		req := createRequest()
		req.BayID = new(liftA)

		_, err := uc.Create(t.Context(), req)
		requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonBayConflict)
		assert.Equal(t, []apperror.FieldViolation{{Field: "conflictBookingId", Issue: otherBook}}, asApp(t, err).Details)
	})

	t.Run("the wrong type, an unknown bay and an id that is none", func(t *testing.T) {
		t.Parallel()

		for name, id := range map[string]string{"type": boothID, "unknown": otherBook, "id": "lift"} {
			uc, d := resourceShop(t, liftJob(), garageBays()...)
			d.created(t)
			d.holding()

			req := createRequest()
			req.BayID = new(id)

			_, err := uc.Create(t.Context(), req)
			require.Error(t, err, name)
			requireField(t, err, "bayId")
		}
	})
}

func TestCreateNamingATechnician(t *testing.T) {
	t.Parallel()

	t.Run("an active member of the staff", func(t *testing.T) {
		t.Parallel()

		uc, d := resourceShop(t, liftJob(), garageBays()...)
		got := d.created(t)
		d.holding()
		d.Staff.EXPECT().Active(mock.Anything, garageID, techID).Return(true, nil)

		req := createRequest()
		req.TechnicianID = new(techID)

		_, err := uc.Create(t.Context(), req)
		require.NoError(t, err)
		assert.Equal(t, techID, *(*got).TechnicianID)
	})

	t.Run("without bays too: the technician alone", func(t *testing.T) {
		t.Parallel()

		uc, d := resourceShop(t, liftJob())
		got := d.created(t)
		d.holding(busy(otherBook, "", otherTech))
		d.Staff.EXPECT().Active(mock.Anything, garageID, techID).Return(true, nil)

		req := createRequest()
		req.TechnicianID = new(techID)

		_, err := uc.Create(t.Context(), req)
		require.NoError(t, err)
		assert.Nil(t, (*got).BayID)
		assert.Equal(t, techID, *(*got).TechnicianID)
	})

	t.Run("someone who is not staff", func(t *testing.T) {
		t.Parallel()

		uc, d := resourceShop(t, liftJob(), garageBays()...)
		d.created(t)
		d.holding()
		d.Staff.EXPECT().Active(mock.Anything, garageID, techID).Return(false, nil)

		req := createRequest()
		req.TechnicianID = new(techID)

		_, err := uc.Create(t.Context(), req)
		requireField(t, err, "technicianId")
	})

	t.Run("a technician busy with another booking", func(t *testing.T) {
		t.Parallel()

		uc, d := resourceShop(t, liftJob(), garageBays()...)
		d.created(t)
		d.holding(busy(otherBook, liftA, techID))
		d.Staff.EXPECT().Active(mock.Anything, garageID, techID).Return(true, nil)

		req := createRequest()
		req.TechnicianID = new(techID)

		_, err := uc.Create(t.Context(), req)
		requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonTechnicianConflict)
		assert.Equal(t, []apperror.FieldViolation{{Field: "conflictBookingId", Issue: otherBook}}, asApp(t, err).Details)
	})

	t.Run("a failed staff lookup and an id that is none", func(t *testing.T) {
		t.Parallel()

		uc, d := resourceShop(t, liftJob(), garageBays()...)
		d.created(t)
		d.holding()
		d.Staff.EXPECT().Active(mock.Anything, garageID, techID).Return(false, errBoom)

		req := createRequest()
		req.TechnicianID = new(techID)

		_, err := uc.Create(t.Context(), req)
		requireApp(t, err, apperror.CodeInternal, "")

		req.TechnicianID = new("nobody")
		_, err = uc.Create(t.Context(), req)
		requireField(t, err, "technicianId")
	})
}

func TestAJobWithoutAnyBayOfItsTypeNeedsNoBay(t *testing.T) {
	t.Parallel()

	// The garage has lifts only: a paint job needs no bay (it holds one slot, and
	// the capacity per slot counts it).
	paint := usecase.JobView{ID: jobID, Name: "Paint", DurationMinutes: 120, BayType: baytype.PaintBooth}

	uc, d := resourceShop(t, paint, garageBays()[0], garageBays()[1])
	got := d.created(t)
	d.holding()

	view, err := uc.Create(t.Context(), createRequest())
	require.NoError(t, err)
	assert.Nil(t, (*got).BayID)
	assert.True(t, view.EndsAt.Equal(at(1, 12, 0)), "the job's two hours all the same")
}

func TestBaylessBookingsCountAgainstTheCapacity(t *testing.T) {
	t.Parallel()

	two := []domain.Held{
		{ID: otherBook, StartsAt: at(1, 10, 0), EndsAt: at(1, 11, 0)}, {ID: otherBook2, StartsAt: at(1, 10, 0), EndsAt: at(1, 11, 0)},
	}
	plain := usecase.JobView{ID: jobID, Name: "Check", DurationMinutes: 30}

	uc, d := resourceShop(t, plain, garageBays()...)
	d.created(t)
	d.holding(two...)

	_, err := uc.Create(t.Context(), createRequest())
	requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonSlotFull)

	req := createRequest()
	req.Overbook = true

	_, err = uc.Create(t.Context(), req)
	require.NoError(t, err, "staff may overbook the bay-less capacity")
}

func TestResourceReadFailures(t *testing.T) {
	t.Parallel()

	t.Run("the bays", func(t *testing.T) {
		t.Parallel()

		uc, d := newUseCase(t)
		d.Jobs.EXPECT().CheckActive(mock.Anything, garageID, mock.Anything).Return(nil)
		d.timezone(zoneName)
		d.settings(shop())
		d.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
		d.bayErr = errBoom

		_, err := uc.Create(t.Context(), createRequest())
		requireApp(t, err, apperror.CodeInternal, "")
	})

	t.Run("the jobs", func(t *testing.T) {
		t.Parallel()

		uc, d := newUseCase(t)
		d.bays = garageBays()
		d.Jobs.EXPECT().CheckActive(mock.Anything, garageID, mock.Anything).Return(nil)
		d.Jobs.EXPECT().Needs(mock.Anything, garageID, mock.Anything).Return(nil, errBoom)
		d.timezone(zoneName)
		d.settings(shop())
		d.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)

		_, err := uc.Create(t.Context(), createRequest())
		requireApp(t, err, apperror.CodeInternal, "")
	})
}

// onBay is a confirmed booking of the lift job tomorrow from 10:00 to 12:00, on
// the bay and with the technician.
func onBay(bayID, technicianID string) *domain.Booking {
	b := stored(domain.StatusConfirmed)
	b.EndsAt = at(1, 12, 0)

	if bayID != "" {
		b.BayID = &bayID
	}

	if technicianID != "" {
		b.TechnicianID = &technicianID
	}

	return b
}

// moving expects the reads of a move of the booking.
func (d *deps) moving(b *domain.Booking) {
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, mock.Anything).Return(b, nil).Maybe()
	d.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil).Maybe()
	d.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil).Maybe()
	d.Audit.EXPECT().Record(mock.Anything, mock.Anything).Return(nil).Maybe()
}

func moveTo(start time.Time) usecase.RescheduleRequest {
	return usecase.RescheduleRequest{GarageID: garageID, BookingID: bookingID, ActorID: actorID, StartsAt: start}
}

func TestMoveKeepsTheBayWhenItIsFreeAndFindsAnotherWhenNot(t *testing.T) {
	t.Parallel()

	t.Run("free", func(t *testing.T) {
		t.Parallel()

		uc, d := resourceShop(t, liftJob(), garageBays()...)
		b := onBay(liftB, "")
		d.moving(b)
		d.holding(busy(otherBook, liftA, ""))

		got, err := uc.Reschedule(t.Context(), moveTo(at(2, 10, 0)))
		require.NoError(t, err)
		assert.Equal(t, liftB, *got.BayID)
		assert.True(t, got.StartsAt.Equal(at(2, 10, 0)))
	})

	t.Run("busy at the new time", func(t *testing.T) {
		t.Parallel()

		uc, d := resourceShop(t, liftJob(), garageBays()...)
		b := onBay(liftB, "")
		d.moving(b)
		d.holding(domain.Held{ID: otherBook, StartsAt: at(2, 10, 0), EndsAt: at(2, 12, 0), BayID: liftB})

		got, err := uc.Reschedule(t.Context(), moveTo(at(2, 10, 0)))
		require.NoError(t, err)
		assert.Equal(t, liftA, *got.BayID, "the first free lift")
	})

	t.Run("no free bay is slot full", func(t *testing.T) {
		t.Parallel()

		uc, d := resourceShop(t, liftJob(), garageBays()...)
		d.moving(onBay(liftB, ""))
		d.holding(
			domain.Held{ID: otherBook, StartsAt: at(2, 10, 0), EndsAt: at(2, 12, 0), BayID: liftB},
			domain.Held{ID: otherBook2, StartsAt: at(2, 10, 0), EndsAt: at(2, 12, 0), BayID: liftA},
		)

		_, err := uc.Reschedule(t.Context(), moveTo(at(2, 10, 0)))
		requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonSlotFull)
	})

	t.Run("a named busy bay is a conflict", func(t *testing.T) {
		t.Parallel()

		uc, d := resourceShop(t, liftJob(), garageBays()...)
		d.moving(onBay(liftB, ""))
		d.holding(domain.Held{ID: otherBook, StartsAt: at(2, 10, 0), EndsAt: at(2, 12, 0), BayID: liftA})

		req := moveTo(at(2, 10, 0))
		req.BayID = new(liftA)

		_, err := uc.Reschedule(t.Context(), req)
		requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonBayConflict)
		assert.Equal(t, []apperror.FieldViolation{{Field: "conflictBookingId", Issue: otherBook}}, asApp(t, err).Details)
	})
}

func TestMoveToAnotherBayAtTheSameStartIsPublished(t *testing.T) {
	t.Parallel()

	uc, d := newUseCaseStrictEvents(t)
	d.bays = garageBays()
	d.Jobs.EXPECT().Needs(mock.Anything, garageID, mock.Anything).Return(needsOf(liftJob()), nil).Maybe()
	d.timezone(zoneName)
	d.settings(shop())
	d.moving(onBay(liftA, ""))
	d.holding()

	event := d.published(t, usecase.EventRescheduled, actorID)

	req := moveTo(at(1, 10, 0))
	req.BayID = new(liftB)

	got, err := uc.Reschedule(t.Context(), req)
	require.NoError(t, err)
	assert.Equal(t, liftB, *got.BayID)
	assert.True(t, got.StartsAt.Equal(at(1, 10, 0)))
	assert.Equal(t, true, (*event)["bay_changed"])
	assert.Equal(t, false, (*event)["technician_changed"])
	assert.Equal(t, (*event)["previous_starts_at"], (*event)["starts_at"])
}

func TestMoveThatChangesNothingChangesNothing(t *testing.T) {
	t.Parallel()

	uc, d := newUseCaseStrictEvents(t)
	d.bays = garageBays()
	d.timezone(zoneName)
	d.settings(shop())
	d.Jobs.EXPECT().Needs(mock.Anything, garageID, mock.Anything).Return(needsOf(liftJob()), nil)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, mock.Anything).Return(onBay(liftA, ""), nil)
	d.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
	d.holding()

	// It names the bay the booking has: nothing is saved, nothing is published.
	req := moveTo(at(1, 10, 0))
	req.BayID = new(liftA)

	got, err := uc.Reschedule(t.Context(), req)
	require.NoError(t, err)
	assert.Equal(t, liftA, *got.BayID)
}

func TestNamingTheTechnicianTheBookingHasDoesNotAskTheStaffAgain(t *testing.T) {
	t.Parallel()

	// The technician left the staff since: the grid sends the booking's technician
	// back with the new start, and only the clash in time is checked.
	uc, d := resourceShop(t, liftJob(), garageBays()...)
	d.moving(onBay(liftA, techID))
	d.holding()
	d.Staff.EXPECT().Active(mock.Anything, mock.Anything, mock.Anything).Return(false, nil).Maybe()

	req := moveTo(at(1, 14, 30))
	req.TechnicianID = new(techID)

	got, err := uc.Reschedule(t.Context(), req)
	require.NoError(t, err)
	assert.Equal(t, techID, *got.TechnicianID)
	d.Staff.AssertNotCalled(t, "Active", mock.Anything, mock.Anything, mock.Anything)

	// A busy one is still refused.
	uc, d = resourceShop(t, liftJob(), garageBays()...)
	d.moving(onBay(liftA, techID))
	d.holding(domain.Held{ID: otherBook, StartsAt: at(1, 14, 30), EndsAt: at(1, 16, 30), BayID: liftB, TechnicianID: techID})

	_, err = uc.Reschedule(t.Context(), req)
	requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonTechnicianConflict)
}

func TestMoveClearsOrChangesTheTechnician(t *testing.T) {
	t.Parallel()

	t.Run("an empty id clears it", func(t *testing.T) {
		t.Parallel()

		uc, d := resourceShop(t, liftJob(), garageBays()...)
		d.moving(onBay(liftA, techID))
		d.holding()

		req := moveTo(at(1, 10, 0))
		req.TechnicianID = new("")

		got, err := uc.Reschedule(t.Context(), req)
		require.NoError(t, err)
		assert.Nil(t, got.TechnicianID)
		assert.Equal(t, liftA, *got.BayID)
	})

	t.Run("clearing the bay of a job that needs one keeps its own while it is free", func(t *testing.T) {
		t.Parallel()

		uc, d := resourceShop(t, liftJob(), garageBays()...)
		d.moving(onBay(liftB, ""))
		d.holding()

		req := moveTo(at(1, 10, 0))
		req.BayID = new("")

		got, err := uc.Reschedule(t.Context(), req)
		require.NoError(t, err)
		assert.Equal(t, liftB, *got.BayID, "any free bay: the one it holds, as it is free")
		d.Events.AssertNotCalled(t, "Publish", mock.Anything, usecase.EventRescheduled, mock.Anything, mock.Anything, mock.Anything)
		d.Repo.AssertNotCalled(t, "SaveBooking", mock.Anything, mock.Anything)
	})

	t.Run("clearing the bay of a job that needs one takes the first free when its own is taken", func(t *testing.T) {
		t.Parallel()

		uc, d := resourceShop(t, liftJob(), garageBays()...)
		d.moving(onBay(liftB, ""))
		d.holding(domain.Held{ID: otherBook, StartsAt: at(1, 10, 0), EndsAt: at(1, 12, 0), BayID: liftB})

		req := moveTo(at(1, 10, 0))
		req.BayID = new("")

		got, err := uc.Reschedule(t.Context(), req)
		require.NoError(t, err)
		assert.Equal(t, liftA, *got.BayID, "R7: the first free lift")
	})

	t.Run("a booking with no bay takes the first free bay when it names an empty one", func(t *testing.T) {
		t.Parallel()

		uc, d := resourceShop(t, liftJob(), garageBays()...)
		d.moving(onBay("", ""))
		d.holding()

		req := moveTo(at(1, 10, 0))
		req.BayID = new("")

		got, err := uc.Reschedule(t.Context(), req)
		require.NoError(t, err)
		assert.Equal(t, liftA, *got.BayID)
	})

	t.Run("a job that needs no bay lets the bay go", func(t *testing.T) {
		t.Parallel()

		uc, d := resourceShop(t, usecase.JobView{ID: jobID, DurationMinutes: 60}, garageBays()...)
		d.moving(onBay(liftA, ""))
		d.holding()

		req := moveTo(at(1, 10, 0))
		req.BayID = new("")

		got, err := uc.Reschedule(t.Context(), req)
		require.NoError(t, err)
		assert.Nil(t, got.BayID)
	})

	t.Run("a job that needs no bay lets the bay go when it moves in time", func(t *testing.T) {
		t.Parallel()

		uc, d := resourceShop(t, usecase.JobView{ID: jobID, DurationMinutes: 60}, garageBays()...)
		d.moving(onBay(liftA, ""))
		d.holding()

		got, err := uc.Reschedule(t.Context(), moveTo(at(1, 14, 30)))
		require.NoError(t, err)
		assert.Nil(t, got.BayID, "the booking counts against the capacity of the slots now")
	})

	t.Run("a job that needs no bay keeps its bay when it stays at its start", func(t *testing.T) {
		t.Parallel()

		uc, d := resourceShop(t, usecase.JobView{ID: jobID, DurationMinutes: 60}, garageBays()...)
		d.moving(onBay(liftA, ""))
		d.holding()
		d.Staff.EXPECT().Active(mock.Anything, garageID, techID).Return(true, nil)

		req := moveTo(at(1, 10, 0))
		req.TechnicianID = new(techID)

		got, err := uc.Reschedule(t.Context(), req)
		require.NoError(t, err)
		assert.Equal(t, liftA, *got.BayID, "a job edited since does not plan the booking again")
	})

	t.Run("the booking's own technician is busy at the new time", func(t *testing.T) {
		t.Parallel()

		uc, d := resourceShop(t, liftJob(), garageBays()...)
		d.moving(onBay(liftA, techID))
		d.holding(domain.Held{ID: otherBook, StartsAt: at(2, 10, 0), EndsAt: at(2, 12, 0), BayID: liftB, TechnicianID: techID})

		_, err := uc.Reschedule(t.Context(), moveTo(at(2, 10, 0)))
		requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonTechnicianConflict)
	})
}

func TestConfirmSetsTheBayAndTechnicianItIsGiven(t *testing.T) {
	t.Parallel()

	uc, d := resourceShop(t, liftJob(), garageBays()...)
	b := stored(domain.StatusRequested)
	b.EndsAt = at(1, 12, 0)
	d.moving(b)
	d.holding(busy(otherBook, liftA, ""))
	d.Staff.EXPECT().Active(mock.Anything, garageID, techID).Return(true, nil)
	d.Customers.EXPECT().Customer(mock.Anything, garageID, customerID).Return(an(), nil)

	got, err := uc.Confirm(t.Context(), usecase.ConfirmRequest{
		GarageID: garageID, BookingID: bookingID, ActorID: actorID, BayID: new(liftB), TechnicianID: new(techID),
	})
	require.NoError(t, err)
	assert.Equal(t, domain.StatusConfirmed, got.Status)
	assert.Equal(t, liftB, *got.BayID)
	assert.Equal(t, techID, *got.TechnicianID)
}

func TestConfirmRefusesABusyBay(t *testing.T) {
	t.Parallel()

	uc, d := resourceShop(t, liftJob(), garageBays()...)
	b := stored(domain.StatusRequested)
	b.EndsAt = at(1, 12, 0)
	d.moving(b)
	d.holding(busy(otherBook, liftA, ""))
	d.Customers.EXPECT().Customer(mock.Anything, garageID, customerID).Return(an(), nil)

	_, err := uc.Confirm(t.Context(), usecase.ConfirmRequest{GarageID: garageID, BookingID: bookingID, ActorID: actorID, BayID: new(liftA)})
	requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonBayConflict)
}

func TestConfirmLocksTheDayOnlyWhenItPlacesAResource(t *testing.T) {
	t.Parallel()

	uc, d := newUseCase(t)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(domain.StatusRequested), nil)
	d.Customers.EXPECT().Customer(mock.Anything, garageID, customerID).Return(an(), nil)
	d.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil)
	d.Audit.EXPECT().Record(mock.Anything, mock.Anything).Return(nil)
	d.timezone(zoneName)
	d.settings(shop())

	_, err := uc.Confirm(t.Context(), usecase.ConfirmRequest{GarageID: garageID, BookingID: bookingID, ActorID: actorID})
	require.NoError(t, err)

	uc, d = newUseCase(t)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(nil, errBoom)

	_, err = uc.Confirm(t.Context(), usecase.ConfirmRequest{GarageID: garageID, BookingID: bookingID, ActorID: actorID, BayID: new(liftA)})
	requireApp(t, err, apperror.CodeInternal, "")

	uc, d = newUseCase(t)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(stored(domain.StatusRequested), nil)
	d.Garages.EXPECT().Timezone(mock.Anything, garageID).Return("", errBoom)

	_, err = uc.Confirm(t.Context(), usecase.ConfirmRequest{GarageID: garageID, BookingID: bookingID, ActorID: actorID, BayID: new(liftA)})
	requireApp(t, err, apperror.CodeInternal, "")

	uc, d = newUseCase(t)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(stored(domain.StatusRequested), nil)
	d.timezone(zoneName)
	d.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(errBoom)

	_, err = uc.Confirm(t.Context(), usecase.ConfirmRequest{GarageID: garageID, BookingID: bookingID, ActorID: actorID, BayID: new(liftA)})
	requireApp(t, err, apperror.CodeInternal, "")
}

func TestStaffSlotsOfAJobSetCountTheBaysOfItsType(t *testing.T) {
	t.Parallel()

	uc, d := resourceShop(t, liftJob(), garageBays()...)
	d.holding(busy(otherBook, liftA, ""), busy(otherBook2, boothID, ""))

	res, err := uc.ListSlots(t.Context(), garageID, "2026-12-03", "2026-12-04", []string{jobID}, "")
	require.NoError(t, err)

	byStart := map[string]usecase.SlotView{}
	for _, s := range res.Slots {
		byStart[s.StartsAt.In(hcm).Format("15:04")] = s
	}

	assert.Equal(t, 2, byStart["10:00"].Capacity, "two lifts")
	assert.Equal(t, 1, byStart["10:00"].Taken, "one of them is busy, the booth is of another type")
	assert.True(t, byStart["10:00"].Free())
	assert.Zero(t, byStart["08:00"].Taken)
	assert.Equal(t, 2, int(byStart["08:00"].EndsAt.Sub(byStart["08:00"].StartsAt).Hours()))

	t.Run("without jobs every slot is one slot with the capacity", func(t *testing.T) {
		t.Parallel()

		uc, d := resourceShop(t, liftJob(), garageBays()...)
		d.holding(busy(otherBook, liftA, ""))

		res, err := uc.ListSlots(t.Context(), garageID, "2026-12-03", "2026-12-04", nil, "")
		require.NoError(t, err)
		require.NotEmpty(t, res.Slots)
		assert.Equal(t, 2, res.Slots[0].Capacity, "the capacity per slot of the settings")
		assert.Equal(t, time.Hour, res.Slots[0].EndsAt.Sub(res.Slots[0].StartsAt))
		assert.Zero(t, res.Slots[0].Taken, "bookings with a bay are not counted against it")
	})

	t.Run("an id that is none", func(t *testing.T) {
		t.Parallel()

		uc, d := newUseCase(t)
		d.timezone(zoneName)
		d.settings(shop())

		_, err := uc.ListSlots(t.Context(), garageID, "2026-12-03", "2026-12-04", []string{"x"}, "")
		requireField(t, err, "jobIds")
	})
}

func TestAConfirmOrMoveThatNamesOnlyATechnicianKeepsTheBay(t *testing.T) {
	t.Parallel()

	t.Run("confirming a booking that has no bay", func(t *testing.T) {
		t.Parallel()

		// Requested before the garage had bays, and both lifts are busy then: it is
		// not refused and does not take a bay for its one-slot interval.
		uc, d := resourceShop(t, liftJob(), garageBays()...)
		b := stored(domain.StatusRequested)
		d.moving(b)
		d.holding(busy(otherBook, liftA, ""), busy(otherBook2, liftB, ""))
		d.Staff.EXPECT().Active(mock.Anything, garageID, techID).Return(true, nil)
		d.Customers.EXPECT().Customer(mock.Anything, garageID, customerID).Return(an(), nil)

		got, err := uc.Confirm(t.Context(), usecase.ConfirmRequest{
			GarageID: garageID, BookingID: bookingID, ActorID: actorID, TechnicianID: new(techID),
		})
		require.NoError(t, err)
		assert.Equal(t, domain.StatusConfirmed, got.Status)
		assert.Nil(t, got.BayID)
		assert.Equal(t, techID, *got.TechnicianID)
		assert.True(t, got.EndsAt.Equal(at(1, 11, 0)), "its interval is not stretched")
	})

	t.Run("a technician-only move at the same start", func(t *testing.T) {
		t.Parallel()

		uc, d := resourceShop(t, liftJob(), garageBays()...)
		d.moving(onBay(liftA, ""))
		d.holding(busy(otherBook, liftB, ""))
		d.Staff.EXPECT().Active(mock.Anything, garageID, techID).Return(true, nil)

		req := moveTo(at(1, 10, 0))
		req.TechnicianID = new(techID)

		got, err := uc.Reschedule(t.Context(), req)
		require.NoError(t, err)
		assert.Equal(t, liftA, *got.BayID)
		assert.Equal(t, techID, *got.TechnicianID)
	})

	t.Run("and one with no bay stays with none", func(t *testing.T) {
		t.Parallel()

		uc, d := resourceShop(t, liftJob(), garageBays()...)
		b := onBay("", "")
		b.EndsAt = at(1, 11, 0)
		d.moving(b)
		d.holding(busy(otherBook, liftA, ""), busy(otherBook2, liftB, ""))
		d.Staff.EXPECT().Active(mock.Anything, garageID, techID).Return(true, nil)

		req := moveTo(at(1, 10, 0))
		req.TechnicianID = new(techID)

		got, err := uc.Reschedule(t.Context(), req)
		require.NoError(t, err)
		assert.Nil(t, got.BayID)
		assert.Equal(t, techID, *got.TechnicianID)
	})
}

func TestConfirmAsksToRunAgainWhenAMoveBroughtTheBookingToAnUnlockedDay(t *testing.T) {
	t.Parallel()

	uc, d := newUseCase(t)
	d.timezone(zoneName)

	read := stored(domain.StatusRequested) // tomorrow, as first read
	moved := stored(domain.StatusRequested)
	moved.StartsAt, moved.EndsAt = at(3, 10, 0), at(3, 12, 0) // where a move left it

	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(read, nil)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(moved, nil)

	var locked []time.Time

	d.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).RunAndReturn(
		func(_ context.Context, _ string, day time.Time) error { locked = append(locked, day); return nil })

	_, err := uc.Confirm(t.Context(), usecase.ConfirmRequest{GarageID: garageID, BookingID: bookingID, ActorID: actorID, BayID: new(liftA)})
	require.ErrorIs(t, err, platformdb.ErrRetryTransaction)
	requireApp(t, err, apperror.CodeUnavailable, apperror.ReasonUnavailable)
	require.Len(t, locked, 1, "no day is locked after the row: the request is run again instead")
	assert.True(t, locked[0].Equal(at(1, 0, 0)))
}

func TestRescheduleAsksToRunAgainWhenAMoveBroughtTheBookingToAnUnlockedDay(t *testing.T) {
	t.Parallel()

	uc, d := resourceShop(t, liftJob(), garageBays()...)

	read := onBay(liftA, "")
	moved := onBay(liftA, "")
	moved.StartsAt, moved.EndsAt = at(4, 10, 0), at(4, 12, 0)

	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(read, nil)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(moved, nil)

	var locked []time.Time

	d.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).RunAndReturn(
		func(_ context.Context, _ string, day time.Time) error { locked = append(locked, day); return nil })

	_, err := uc.Reschedule(t.Context(), moveTo(at(2, 10, 0)))
	require.ErrorIs(t, err, platformdb.ErrRetryTransaction)
	require.Len(t, locked, 2, "the two days of the move, and none after the row lock")
}

func TestRescheduleLocksTheDayTheBookingMovedToFirstWhenRunAgain(t *testing.T) {
	t.Parallel()

	uc, d := resourceShop(t, liftJob(), garageBays()...)

	// The second run reads the booking where the move left it: day 4, moving to day 2.
	b := onBay(liftA, "")
	b.StartsAt, b.EndsAt = at(4, 10, 0), at(4, 12, 0)

	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, mock.Anything).Return(b, nil)
	d.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil)
	d.Audit.EXPECT().Record(mock.Anything, mock.Anything).Return(nil).Maybe()
	d.holding()

	var locked []time.Time

	d.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).RunAndReturn(
		func(_ context.Context, _ string, day time.Time) error { locked = append(locked, day); return nil })

	_, err := uc.Reschedule(t.Context(), moveTo(at(2, 10, 0)))
	require.NoError(t, err)
	require.Len(t, locked, 2)
	assert.True(t, locked[0].Equal(at(2, 0, 0)), "the earlier day first")
	assert.True(t, locked[1].Equal(at(4, 0, 0)))
}

func TestAMoveDoesNotCollideWithTheBookingItself(t *testing.T) {
	t.Parallel()

	own := domain.Held{ID: bookingID, StartsAt: at(1, 9, 0), EndsAt: at(1, 11, 0), BayID: liftA}

	t.Run("the slot list leaves the booking out when asked", func(t *testing.T) {
		t.Parallel()

		uc, d := resourceShop(t, liftJob(), garageBays()[0])
		d.holding(own)

		takenAt := func(exclude string) int {
			res, err := uc.ListSlots(t.Context(), garageID, "2026-12-03", "2026-12-04", []string{jobID}, exclude)
			require.NoError(t, err)

			for _, s := range res.Slots {
				if s.StartsAt.Equal(at(1, 10, 0)) {
					return s.Taken
				}
			}

			require.FailNow(t, "10:00 is not a start")

			return 0
		}

		assert.Equal(t, 1, takenAt(""), "the only lift is held by the booking from 09:00")
		assert.Zero(t, takenAt(bookingID), "left out, the lift is free at 10:00")
	})

	t.Run("a malformed id to leave out is refused", func(t *testing.T) {
		t.Parallel()

		uc, _ := resourceShop(t, liftJob(), garageBays()[0])

		_, err := uc.ListSlots(t.Context(), garageID, "2026-12-03", "2026-12-04", []string{jobID}, "nope")
		requireField(t, err, "excludeBookingId")
	})

	t.Run("a move to an overlapping start on the only lift is accepted", func(t *testing.T) {
		t.Parallel()

		uc, d := resourceShop(t, liftJob(), garageBays()[0])
		b := onBay(liftA, "")
		b.StartsAt, b.EndsAt = at(1, 9, 0), at(1, 11, 0)
		d.moving(b)
		d.holding(own)

		got, err := uc.Reschedule(t.Context(), moveTo(at(1, 10, 0)))
		require.NoError(t, err)
		assert.Equal(t, liftA, *got.BayID, "the lift is still the booking's own")
		assert.True(t, got.EndsAt.Equal(at(1, 12, 0)))
	})
}

func TestStaffSlotsAtMostTenJobs(t *testing.T) {
	t.Parallel()

	uc, _ := resourceShop(t, liftJob(), garageBays()...)

	ids := make([]string, 11)
	for i := range ids {
		ids[i] = uuid.NewString()
	}

	_, err := uc.ListSlots(t.Context(), garageID, "2026-12-03", "2026-12-04", ids, "")
	requireField(t, err, "jobIds")
}
