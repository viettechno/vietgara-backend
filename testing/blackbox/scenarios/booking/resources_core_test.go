package booking_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	bookingv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/booking/v1"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/viettechno/vietgara-backend/testing/blackbox/client"
	"github.com/viettechno/vietgara-backend/testing/blackbox/fixture"
)

// The core scenarios of Release 14.3 at the API. The grid's drag and drop and
// what the screens show stay manual; the rules behind them are checked here.

// Scenario: E2E-BKG-040 (partial): a lift cannot be double-booked: a booking
// with a free lift chosen is accepted, one with an occupied lift chosen is refused
// BOOKING_BAY_CONFLICT naming the booking in the way, and a move onto a bay of a
// type the job does not need is refused. The drag on the grid is manual.
func TestALiftCannotBeDoubleBooked(t *testing.T) {
	t.Parallel()

	b := newBays(t, "bkg040")
	lift1 := b.bay(t, "Lift 1", lift, 1)
	lift2 := b.bay(t, "Lift 2", lift, 2)
	booth := b.bay(t, "Paint booth", paintBay, 3)

	start := at(workingDay(wholeDay), 9, 0)

	first := b.bookingOf(start, b.LiftJobID)
	first.BayId = new(lift1.GetId())
	b1 := b.mustCreate(t, first)
	require.Equal(t, lift1.GetId(), b1.GetBayId())

	second := b.bookingOf(start, b.LiftJobID)
	second.BayId = new(lift2.GetId())
	b2 := b.mustCreate(t, second)
	assert.Equal(t, lift2.GetId(), b2.GetBayId(), "the free lift chosen")

	third := b.bookingOf(start, b.LiftJobID)
	third.BayId = new(lift1.GetId())
	_, err := b.create(t, third)
	fixture.RequireAPIError(t, err, http.StatusConflict, "BOOKING_BAY_CONFLICT")
	assert.Equal(t, []client.ErrorDetail{{Field: "conflictBookingId", Issue: b1.GetId()}}, client.AsAPIError(err).Details)

	api := b.Owner.API

	_, err = api.MoveBooking(t.Context(), b.GarageID, b2.GetId(), &bookingv1.MoveBookingRequest{
		StartsAt: timestamppb.New(start), BayId: new(booth.GetId()),
	})
	fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "VALIDATION_ERROR")

	unchanged, err := api.GetBooking(t.Context(), b.GarageID, b2.GetId())
	require.NoError(t, err)
	assert.Equal(t, lift2.GetId(), unchanged.GetBayId(), "the booking stays on its lift")
}

// Scenario: E2E-BKG-041 (partial): a technician's booking holds the technician
// for its whole duration: a booking that starts inside it is refused
// BOOKING_TECHNICIAN_CONFLICT naming it, and one that starts at its end is
// accepted (intervals are half-open). The grid by technician is manual.
func TestATechnicianIsHeldForTheWholeBooking(t *testing.T) {
	t.Parallel()

	b := newBays(t, "bkg041")
	b.bay(t, "Lift 1", lift, 1)
	b.bay(t, "Lift 2", lift, 2)

	techID := b.AddStaff(t, "Technician").Session.GetUser().GetId()
	start := at(workingDay(wholeDay), 13, 30)

	// The lift job lasts two hours: 13:30 to 15:30.
	firstReq := b.bookingOf(start, b.LiftJobID)
	firstReq.TechnicianId = &techID
	first := b.mustCreate(t, firstReq)
	require.True(t, first.GetEndsAt().AsTime().Equal(start.Add(2*time.Hour)))

	inside := b.bookingOf(start.Add(time.Hour), b.LiftJobID)
	inside.TechnicianId = &techID
	_, err := b.create(t, inside)
	fixture.RequireAPIError(t, err, http.StatusConflict, "BOOKING_TECHNICIAN_CONFLICT")
	assert.Equal(t, []client.ErrorDetail{{Field: "conflictBookingId", Issue: first.GetId()}}, client.AsAPIError(err).Details)

	atEnd := b.bookingOf(start.Add(2*time.Hour), b.LiftJobID)
	atEnd.TechnicianId = &techID
	after := b.mustCreate(t, atEnd)
	assert.Equal(t, techID, after.GetTechnicianId(), "the start at the end of the first booking")
}

// Scenario: E2E-BKG-042 (partial): with bays, a slot is free only when a bay
// of the first needed type is free: the paint job's slot list leaves out the
// starts that overlap the booked paint booth, the lift job's does not, and a
// booking of a lift job and a paint job holds a lift only while the booth is
// taken (D58). The public page's automatic bay is covered by E2E-BKG-055.
func TestASlotNeedsABayOfTheFirstNeededType(t *testing.T) {
	t.Parallel()

	b := newBays(t, "bkg042")
	b.bay(t, "Lift 1", lift, 1)
	booth := b.bay(t, "Paint booth", paintBay, 2)

	day := workingDay(wholeDay)
	paintStart := at(day, 14, 30) // the paint job lasts one hour: 14:30 to 15:30
	painted := b.mustCreate(t, b.bookingOf(paintStart, b.PaintJob))
	require.Equal(t, booth.GetId(), painted.GetBayId())

	starts := func(job string) map[time.Time]*bookingv1.BookingSlot {
		res, err := b.Owner.API.ListBookingSlotsFor(t.Context(), b.GarageID, dateOf(day), next(day), []string{job})
		require.NoError(t, err)

		out := map[time.Time]*bookingv1.BookingSlot{}
		for _, s := range res.GetData() {
			out[s.GetStartsAt().AsTime().UTC()] = s
		}

		return out
	}

	paintSlots := starts(b.PaintJob)
	if s, ok := paintSlots[paintStart.UTC()]; ok {
		assert.GreaterOrEqual(t, s.GetTaken(), s.GetCapacity(), "the only paint booth is taken at 14:30")
	}

	liftSlots := starts(b.LiftJobID)
	s, ok := liftSlots[paintStart.UTC()]
	require.True(t, ok, "the lift job can start at 14:30")
	assert.Less(t, s.GetTaken(), s.GetCapacity(), "the paint booth does not matter for the lift job")

	// A lift job and then a paint job: only the lift is checked and held.
	both := b.mustCreate(t, b.bookingOf(paintStart, b.LiftJobID, b.PaintJob))
	assert.NotEqual(t, booth.GetId(), both.GetBayId(), "the lift, not the paint booth")
}

// Scenario: E2E-BKG-043: a garage without bays keeps the simple capacity
// model: two bookings at one start fill a capacity of 2, a third is refused
// BOOKING_SLOT_FULL, and no booking holds a bay.
func TestAGarageWithoutBaysCountsCapacityOnly(t *testing.T) {
	t.Parallel()

	k := newKit(t, "bkg043")
	start := at(workingDay(wholeDay), 10, 0)

	first := k.mustBook(t, start)
	second := k.mustBook(t, start)
	assert.Empty(t, first.GetBayId(), "no bay without bays")
	assert.Empty(t, second.GetBayId())

	_, err := k.book(t, k.Owner.API, start, false)
	fixture.RequireAPIError(t, err, http.StatusConflict, "BOOKING_SLOT_FULL")

	slot := k.slotAt(t, start)
	assert.EqualValues(t, 2, slot.GetCapacity())
	assert.EqualValues(t, 2, slot.GetTaken())
}
