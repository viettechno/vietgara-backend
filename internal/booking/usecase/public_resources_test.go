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
)

// visitorBays is the garage with two lifts and a paint booth, a two-hour lift job
// and a lift busy tomorrow from 10:00 to 12:00.
func (e *publicEnv) visitorBays() {
	e.bays = garageBays()
	e.Jobs.EXPECT().CheckActive(mock.Anything, garageID, []string{jobID}).Return(nil)
	e.Jobs.EXPECT().Needs(mock.Anything, garageID, []string{jobID}).Return(needsOf(liftJob()), nil).Maybe()
	e.Repo.EXPECT().LockContact(mock.Anything, hashOf("visitor@example.test")).Return(nil)
	e.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
	e.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil).Maybe()
	e.holding(busy(otherBook, liftA, ""))
}

func TestPublicCreateHoldsTheFirstFreeBayForTheWholeJob(t *testing.T) {
	t.Parallel()

	public, _, e := newPublic(t)
	e.slugKnown()
	e.captchaOff()
	e.pageOpen(openSettings())
	e.visitorBays()
	e.Repo.EXPECT().CountOpen(mock.Anything, garageID, hashOf("visitor@example.test"), "", is(now)).Return(0, nil)
	e.Repo.EXPECT().CountOpenPlatform(mock.Anything, hashOf("visitor@example.test"), "", is(now)).Return(0, nil)

	var created *domain.Booking

	e.Repo.EXPECT().CreateBooking(mock.Anything, mock.Anything).Run(func(_ context.Context, b *domain.Booking) { created = b }).Return(nil)
	e.OTPs.EXPECT().Put(mock.Anything, mock.Anything, mock.Anything).Return(nil)
	e.Mailer.EXPECT().SendCode(mock.Anything, mock.Anything).Return(nil)

	_, err := public.Create(t.Context(), visitor())
	require.NoError(t, err)

	require.NotNil(t, created)
	require.NotNil(t, created.BayID)
	assert.Equal(t, liftB, *created.BayID, "the first lift is taken: the visitor is given the second")
	assert.True(t, created.EndsAt.Equal(at(1, 12, 0)), "the job's two hours")
	assert.Nil(t, created.TechnicianID, "a visitor never names a technician")
}

func TestPublicSlotsOfAJobSetListTheStartsWhereItFits(t *testing.T) {
	t.Parallel()

	public, _, e := newPublic(t)
	e.slugKnown()
	e.pageOpen(openSettings())
	e.bays = garageBays()[:1] // one lift only
	e.Jobs.EXPECT().Needs(mock.Anything, garageID, []string{jobID}).Return(needsOf(liftJob()), nil)
	e.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil)
	e.holding(busy(otherBook, liftA, ""))

	got, err := public.ListSlots(t.Context(), slug, "2026-12-03", "2026-12-04", []string{jobID})
	require.NoError(t, err)

	var starts []string

	for _, s := range got.Starts {
		starts = append(starts, s.In(hcm).Format("15:04"))
	}

	assert.Equal(t, []string{"08:00", "13:30", "14:30", "15:30"}, starts, "the lift is busy from 10:00, and two hours must fit the hours")
}

func TestPublicSlotsIgnoreAJobOfAnotherGarage(t *testing.T) {
	t.Parallel()

	const foreignJob = "99999999-9999-9999-9999-999999999999"

	public, _, e := newPublic(t)
	e.slugKnown()
	e.pageOpen(openSettings())
	e.bays = garageBays()[:1]
	// The jobs are looked up in the garage of the page: a job of another garage is
	// not found there, like an unknown id.
	e.Jobs.EXPECT().Needs(mock.Anything, garageID, []string{foreignJob}).Return(nil, nil)
	e.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil)
	e.holding()

	got, err := public.ListSlots(t.Context(), slug, "2026-12-03", "2026-12-04", []string{foreignJob})
	require.NoError(t, err)

	var starts []string

	for _, s := range got.Starts {
		starts = append(starts, s.In(hcm).Format("15:04"))
	}

	assert.Contains(t, starts, "10:00", "no job is known: slots of one slot, no bay checked")
	assert.Len(t, starts, 8, "every start of the day: 08:00-11:00 and 13:30-17:30")
}

func TestPublicSlotsOfAJobSetRefuseAnIdThatIsNone(t *testing.T) {
	t.Parallel()

	public, _, e := newPublic(t)
	e.slugKnown()
	e.pageOpen(openSettings())

	_, err := public.ListSlots(t.Context(), slug, "2026-12-03", "2026-12-04", []string{"not-an-id"})
	requireField(t, err, "jobIds")
}

func TestPublicRescheduleDropsABusyTechnicianAndFindsAFreeBay(t *testing.T) {
	t.Parallel()

	public, _, e := newPublic(t)
	start := at(2, 14, 30)

	booked := verifiedAt(domain.StatusConfirmed, at(1, 10, 0))
	booked.EndsAt = at(1, 12, 0)
	booked.BayID, booked.TechnicianID = new(liftA), new(techID)

	e.bays = garageBays()
	e.Jobs.EXPECT().Needs(mock.Anything, garageID, mock.Anything).Return(needsOf(liftJob()), nil)
	e.movable(openSettings(), booked, booked)
	e.Repo.EXPECT().LockContact(mock.Anything, hashOf("visitor@example.test")).Return(nil)
	e.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
	e.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil)
	// The booking's lift and its technician are held by another booking then.
	e.holding(domain.Held{ID: otherBook, StartsAt: start, EndsAt: start.Add(2 * time.Hour), BayID: liftA, TechnicianID: techID})
	e.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil)

	event := e.published(t, usecase.EventRescheduled, "")

	e.expectView(0)

	got, err := public.Reschedule(t.Context(), manageToken(t), start)
	require.NoError(t, err)
	assert.True(t, got.StartsAt.Equal(start))
	assert.Equal(t, true, (*event)["bay_changed"])
	assert.Equal(t, true, (*event)["technician_changed"])
}

func TestPublicRescheduleDoesNotCollideWithTheBookingItself(t *testing.T) {
	t.Parallel()

	public, _, e := newPublic(t)
	start := at(1, 10, 0)

	// The only lift is held by the booking itself from 09:00 to 11:00: moving it to
	// 10:00 overlaps its own interval.
	booked := verifiedAt(domain.StatusConfirmed, at(1, 9, 0))
	booked.EndsAt = at(1, 11, 0)
	booked.BayID = new(liftA)

	e.bays = garageBays()[:1]
	e.Jobs.EXPECT().Needs(mock.Anything, garageID, mock.Anything).Return(needsOf(liftJob()), nil)
	e.movable(openSettings(), booked, booked)
	e.Repo.EXPECT().LockContact(mock.Anything, hashOf("visitor@example.test")).Return(nil)
	e.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
	e.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil)
	e.holding(domain.Held{ID: booked.ID, StartsAt: at(1, 9, 0), EndsAt: at(1, 11, 0), BayID: liftA})
	e.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil)

	event := e.published(t, usecase.EventRescheduled, "")

	e.expectView(0)

	got, err := public.Reschedule(t.Context(), manageToken(t), start)
	require.NoError(t, err)
	assert.True(t, got.StartsAt.Equal(start))
	assert.Equal(t, false, (*event)["bay_changed"], "the lift is the booking's own")
}

func TestPublicSlotsAtMostTenJobs(t *testing.T) {
	t.Parallel()

	public, _, e := newPublic(t)
	e.slugKnown()
	e.pageOpen(openSettings())

	ids := make([]string, 11)
	for i := range ids {
		ids[i] = uuid.NewString()
	}

	_, err := public.ListSlots(t.Context(), slug, "2026-12-03", "2026-12-04", ids)
	requireField(t, err, "jobIds")
}
