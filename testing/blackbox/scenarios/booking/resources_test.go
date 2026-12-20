package booking_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	bookingv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/booking/v1"
	cataloguev1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/catalogue/v1"
	commonv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/common/v1"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/viettechno/vietgara-backend/testing/blackbox/client"
	"github.com/viettechno/vietgara-backend/testing/blackbox/fixture"
)

// The scenarios of Release 14.3 (bays, technicians and the grid's move). They are
// tagged "Proposed" until the E2E scenarios are written in vietgara-docs: a
// "Scenario:" tag naming an ID the docs do not have fails the traceability check.

const (
	lift     = commonv1.BayType_BAY_TYPE_LIFT
	paintBay = commonv1.BayType_BAY_TYPE_PAINT_BOOTH
	// wholeDay is how many working days after tomorrow the scenarios book.
	wholeDay = 1
)

// bays is a garage with a job of two hours that needs a lift, one that needs a
// paint booth, and the bays the scenarios add.
type bays struct {
	*kit

	LiftJobID string
	PaintJob  string
}

func newBays(t *testing.T, label string) *bays {
	t.Helper()

	k := newKit(t, label)
	api := k.Owner.API

	liftJob, err := api.CreateJob(t.Context(), k.GarageID, &cataloguev1.Job{
		Name: "QA Brake service " + label, LaborPrice: 300000, DurationMinutes: 120, BayType: lift,
	})
	require.NoError(t, err)
	assert.Equal(t, lift, liftJob.GetBayType())

	paintJob, err := api.CreateJob(t.Context(), k.GarageID, &cataloguev1.Job{
		Name: "QA Respray " + label, LaborPrice: 900000, DurationMinutes: 60, BayType: paintBay,
	})
	require.NoError(t, err)

	return &bays{kit: k, LiftJobID: liftJob.GetId(), PaintJob: paintJob.GetId()}
}

// bay adds a bay and returns it.
func (b *bays) bay(t *testing.T, name string, kind commonv1.BayType, order int32) *bookingv1.Bay {
	t.Helper()

	got, err := b.Owner.API.CreateBay(t.Context(), b.GarageID, &bookingv1.Bay{Name: name, Type: kind, SortOrder: order})
	require.NoError(t, err)

	return got
}

// request is a manual booking of the jobs at start.
func (b *bays) bookingOf(start time.Time, jobs ...string) *bookingv1.CreateBookingRequest {
	req := b.request(start, false)
	req.JobIds = jobs

	return req
}

func (b *bays) create(t *testing.T, req *bookingv1.CreateBookingRequest) (*bookingv1.Booking, error) {
	t.Helper()

	return b.Owner.API.WithIdempotencyKey(uuid.NewString()).CreateBooking(t.Context(), b.GarageID, req)
}

func (b *bays) mustCreate(t *testing.T, req *bookingv1.CreateBookingRequest) *bookingv1.Booking {
	t.Helper()

	got, err := b.create(t, req)
	require.NoError(t, err)

	return got
}

// publicStarts lists the clock times ("15:04") of the starts of a public slot list.
func publicStarts(res *bookingv1.ListPublicSlotsResponse) []string {
	out := make([]string, len(res.GetData()))
	for i, s := range res.GetData() {
		out[i] = s.GetStartsAt().AsTime().In(ict).Format("15:04")
	}

	return out
}

// Proposed scenario (E2E-BKG-052): with two lifts and a paint booth a lift is never held twice: the
// bookings of a job that needs a lift take the lifts in their order, a third at
// the same time is refused BOOKING_SLOT_FULL even with the overbooking choice, the
// paint booth stays free for its own jobs, and the bay-aware slot list counts the
// lifts.
func TestTwoLiftsAndABoothCannotBeDoubleBooked(t *testing.T) {
	t.Parallel()

	b := newBays(t, "bkg052")
	lift2 := b.bay(t, "Lift 2", lift, 2)
	lift1 := b.bay(t, "Lift 1", lift, 1)
	booth := b.bay(t, "Booth", paintBay, 3)

	listed, err := b.Owner.API.ListBays(t.Context(), b.GarageID, false)
	require.NoError(t, err)
	require.Len(t, listed, 3)
	assert.Equal(t, []string{lift1.GetId(), lift2.GetId(), booth.GetId()}, []string{listed[0].GetId(), listed[1].GetId(), listed[2].GetId()},
		"by sort order")

	start := at(workingDay(wholeDay), 10, 0)

	first := b.mustCreate(t, b.bookingOf(start, b.LiftJobID))
	second := b.mustCreate(t, b.bookingOf(start, b.LiftJobID))

	assert.Equal(t, lift1.GetId(), first.GetBayId(), "the first free lift by sort order")
	assert.Equal(t, lift2.GetId(), second.GetBayId())
	assert.True(t, first.GetEndsAt().AsTime().Equal(start.Add(2*time.Hour)), "the booking lasts as long as its job")

	// Not a third, not even overbooked: a bay is never held twice.
	third := b.bookingOf(start, b.LiftJobID)
	_, err = b.create(t, third)
	fixture.RequireAPIError(t, err, http.StatusConflict, "BOOKING_SLOT_FULL")
	assert.NotEmpty(t, client.AsAPIError(err).Details, "the next free starts")

	third.Overbook = true
	_, err = b.create(t, third)
	fixture.RequireAPIError(t, err, http.StatusConflict, "BOOKING_SLOT_FULL")

	// A booking that overlaps only the first hour is refused too: both lifts are
	// busy from 10:00.
	_, err = b.create(t, b.bookingOf(start.Add(-time.Hour), b.LiftJobID))
	fixture.RequireAPIError(t, err, http.StatusConflict, "BOOKING_SLOT_FULL")

	// The paint booth is free for its own job.
	paint := b.mustCreate(t, b.bookingOf(start, b.PaintJob))
	assert.Equal(t, booth.GetId(), paint.GetBayId())

	// The slot list for the lift job counts the lifts: two places, both in use.
	slots, err := b.Owner.API.ListBookingSlotsFor(t.Context(), b.GarageID, dateOf(start), next(start), []string{b.LiftJobID})
	require.NoError(t, err)

	var found bool

	for _, s := range slots.GetData() {
		if s.GetStartsAt().AsTime().Equal(start) {
			found = true

			assert.EqualValues(t, 2, s.GetCapacity(), "the two lifts")
			assert.EqualValues(t, 2, s.GetTaken())
			assert.True(t, s.GetEndsAt().AsTime().Equal(start.Add(2*time.Hour)), "a slot as long as the job")
		}
	}

	assert.True(t, found, "the start is in the list")
}

// Proposed scenario (E2E-BKG-053): a booking moved to an occupied bay is refused
// BOOKING_BAY_CONFLICT, naming the booking in the way; moved to a free bay or
// another start it keeps its place, and the move is one the calendar can drag.
func TestMovingABookingToAnOccupiedBayIsRefused(t *testing.T) {
	t.Parallel()

	b := newBays(t, "bkg053")
	lift1 := b.bay(t, "Lift 1", lift, 1)
	lift2 := b.bay(t, "Lift 2", lift, 2)
	b.bay(t, "Lift 3", lift, 3)

	day := workingDay(wholeDay)
	start := at(day, 10, 0)

	onFirst := b.mustCreate(t, b.bookingOf(start, b.LiftJobID))
	onSecond := b.mustCreate(t, b.bookingOf(start, b.LiftJobID))
	require.Equal(t, lift1.GetId(), onFirst.GetBayId())
	require.Equal(t, lift2.GetId(), onSecond.GetBayId())

	api := b.Owner.API

	_, err := api.MoveBooking(t.Context(), b.GarageID, onSecond.GetId(), &bookingv1.MoveBookingRequest{
		StartsAt: timestamppb.New(start), BayId: new(lift1.GetId()),
	})
	fixture.RequireAPIError(t, err, http.StatusConflict, "BOOKING_BAY_CONFLICT")
	assert.Equal(t, []client.ErrorDetail{{Field: "conflictBookingId", Issue: onFirst.GetId()}}, client.AsAPIError(err).Details)

	unchanged, err := api.GetBooking(t.Context(), b.GarageID, onSecond.GetId())
	require.NoError(t, err)
	assert.Equal(t, lift2.GetId(), unchanged.GetBayId())

	// To the free third lift, at the same start: the bay changes, nothing else.
	freeBay := ""

	bayList, err := api.ListBays(t.Context(), b.GarageID, false)
	require.NoError(t, err)

	for _, bay := range bayList {
		if bay.GetName() == "Lift 3" {
			freeBay = bay.GetId()
		}
	}

	moved, err := api.MoveBooking(t.Context(), b.GarageID, onSecond.GetId(), &bookingv1.MoveBookingRequest{
		StartsAt: timestamppb.New(start), BayId: &freeBay,
	})
	require.NoError(t, err)
	assert.Equal(t, freeBay, moved.GetBayId())
	assert.True(t, moved.GetStartsAt().AsTime().Equal(start))

	// Another start, keeping the bay when it is free there.
	later := at(day, 13, 30)
	moved, err = api.MoveBooking(t.Context(), b.GarageID, onSecond.GetId(), &bookingv1.MoveBookingRequest{StartsAt: timestamppb.New(later)})
	require.NoError(t, err)
	assert.True(t, moved.GetStartsAt().AsTime().Equal(later))
	assert.True(t, moved.GetEndsAt().AsTime().Equal(later.Add(2*time.Hour)))
	assert.Equal(t, freeBay, moved.GetBayId(), "the bay it had")

	// A bay of another type is not a bay for the lift job.
	booth := b.bay(t, "Booth", paintBay, 4)
	_, err = api.MoveBooking(t.Context(), b.GarageID, onSecond.GetId(), &bookingv1.MoveBookingRequest{
		StartsAt: timestamppb.New(later), BayId: new(booth.GetId()),
	})
	fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "VALIDATION_ERROR")
}

// Proposed scenario (E2E-BKG-054): a booking with a technician is returned with
// that technician; a technician who is busy at the time is refused
// BOOKING_TECHNICIAN_CONFLICT, and a user who is no staff of the garage is refused
// a validation error on technicianId.
func TestABookingWithATechnician(t *testing.T) {
	t.Parallel()

	b := newBays(t, "bkg054")
	b.bay(t, "Lift 1", lift, 1)
	b.bay(t, "Lift 2", lift, 2)

	tech := b.AddStaff(t, "Technician")
	techID := tech.Session.GetUser().GetId()
	start := at(workingDay(wholeDay), 14, 30)

	req := b.bookingOf(start, b.LiftJobID)
	req.TechnicianId = &techID

	first := b.mustCreate(t, req)
	assert.Equal(t, techID, first.GetTechnicianId())

	got, err := b.Owner.API.GetBooking(t.Context(), b.GarageID, first.GetId())
	require.NoError(t, err)
	assert.Equal(t, techID, got.GetTechnicianId(), "read back")

	// The same technician an hour later is busy: a second lift is free, the person is not.
	overlap := b.bookingOf(start.Add(time.Hour), b.LiftJobID)
	overlap.TechnicianId = &techID

	_, err = b.create(t, overlap)
	fixture.RequireAPIError(t, err, http.StatusConflict, "BOOKING_TECHNICIAN_CONFLICT")
	assert.Equal(t, []client.ErrorDetail{{Field: "conflictBookingId", Issue: first.GetId()}}, client.AsAPIError(err).Details)

	// A user who is no staff of the garage.
	stranger := fixture.NewVerifiedOwner(t, "stranger").Session.GetUser().GetId()
	nobody := b.bookingOf(at(workingDay(wholeDay+1), 10, 0), b.LiftJobID)
	nobody.TechnicianId = &stranger

	_, err = b.create(t, nobody)
	fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "VALIDATION_ERROR")
	assert.Equal(t, "technicianId", client.AsAPIError(err).Details[0].Field)

	// The grid clears the technician with an empty id.
	cleared, err := b.Owner.API.MoveBooking(t.Context(), b.GarageID, first.GetId(), &bookingv1.MoveBookingRequest{
		StartsAt: timestamppb.New(start), TechnicianId: new(""),
	})
	require.NoError(t, err)
	assert.Empty(t, cleared.GetTechnicianId())
	assert.NotEmpty(t, cleared.GetBayId(), "the bay stays")

	// Naming only a technician at the same start keeps the bay.
	again, err := b.Owner.API.MoveBooking(t.Context(), b.GarageID, first.GetId(), &bookingv1.MoveBookingRequest{
		StartsAt: timestamppb.New(start), TechnicianId: &techID,
	})
	require.NoError(t, err)
	assert.Equal(t, techID, again.GetTechnicianId())
	assert.Equal(t, cleared.GetBayId(), again.GetBayId(), "the bay it had")
}

// Proposed scenario (E2E-BKG-055): a visitor books a job that takes two hours: the
// public slot list offers the starts where the whole job fits, without counts, the
// booking lasts as long as its job and holds a bay, and a start that cuts the
// lunch break is not offered.
func TestAPublicBookingOfALongJobHoldsSeveralSlots(t *testing.T) {
	t.Parallel()

	b := newBays(t, "bkg055")
	lift1 := b.bay(t, "Lift 1", lift, 1)

	day := workingDay(wholeDay + 1)

	slots, err := fixture.Anonymous(t).ListPublicSlotsFor(t.Context(), b.Slug, dateOf(day), next(day), []string{b.LiftJobID})
	require.NoError(t, err)

	offered := publicStarts(slots)

	assert.Equal(t, []string{"08:00", "09:00", "10:00", "13:30", "14:30", "15:30"}, offered, "two hours must fit before the lunch break or the evening")

	v := newVisitor(t, "bkg055")
	start := at(day, 10, 0)

	req := b.publicRequest(v, start)
	req.JobIds = []string{b.LiftJobID}

	created, err := fixture.Anonymous(t).CreatePublicBooking(t.Context(), req)
	require.NoError(t, err)

	verified := mustVerify(t, v, created)
	assert.True(t, verified.GetBooking().GetEndsAt().AsTime().Equal(start.Add(2*time.Hour)))

	booking, err := b.Owner.API.GetBooking(t.Context(), b.GarageID, created.GetId())
	require.NoError(t, err)
	assert.Equal(t, lift1.GetId(), booking.GetBayId(), "a visitor never names a bay: the first free one is held")
	assert.Empty(t, booking.GetTechnicianId())

	// The only lift is busy from 10:00 to 12:00: the starts that overlap are gone.
	after, err := fixture.Anonymous(t).ListPublicSlotsFor(t.Context(), b.Slug, dateOf(day), next(day), []string{b.LiftJobID})
	require.NoError(t, err)

	assert.Equal(t, []string{"08:00", "13:30", "14:30", "15:30"}, publicStarts(after))

	other := newVisitor(t, "bkg055b")
	otherReq := b.publicRequest(other, at(day, 9, 0))
	otherReq.JobIds = []string{b.LiftJobID}

	_, err = fixture.Anonymous(t).CreatePublicBooking(t.Context(), otherReq)
	fixture.RequireAPIError(t, err, http.StatusConflict, "BOOKING_SLOT_FULL")
}

// Proposed scenario (E2E-BKG-056): a bay with future bookings cannot be
// deactivated: BAY_IN_USE lists the bookings; once they are moved or cancelled it
// can, and a bay name is unique in the garage.
func TestDeactivatingABayInUseIsRefused(t *testing.T) {
	t.Parallel()

	b := newBays(t, "bkg056")
	bay := b.bay(t, "Lift 1", lift, 1)
	api := b.Owner.API

	_, err := api.CreateBay(t.Context(), b.GarageID, &bookingv1.Bay{Name: "lift 1", Type: lift})
	fixture.RequireAPIError(t, err, http.StatusConflict, "")

	booking := b.mustCreate(t, b.bookingOf(at(workingDay(wholeDay), 10, 0), b.LiftJobID))
	require.Equal(t, bay.GetId(), booking.GetBayId())

	off := &bookingv1.Bay{IsActive: false}

	_, err = api.UpdateBay(t.Context(), b.GarageID, bay.GetId(), off, "is_active")
	fixture.RequireAPIError(t, err, http.StatusConflict, "BAY_IN_USE")
	assert.Equal(t, []client.ErrorDetail{{Field: "bookingIds", Issue: booking.GetId()}}, client.AsAPIError(err).Details)

	_, err = api.UpdateBay(t.Context(), b.GarageID, bay.GetId(), &bookingv1.Bay{Type: commonv1.BayType_BAY_TYPE_WASH}, "type")
	fixture.RequireAPIError(t, err, http.StatusConflict, "BAY_IN_USE")

	still, err := api.ListBays(t.Context(), b.GarageID, false)
	require.NoError(t, err)
	require.Len(t, still, 1)

	// Renaming is not a change of use.
	renamed, err := api.UpdateBay(t.Context(), b.GarageID, bay.GetId(), &bookingv1.Bay{Name: "Front lift"}, "name")
	require.NoError(t, err)
	assert.Equal(t, "Front lift", renamed.GetName())

	_, err = api.CancelBooking(t.Context(), b.GarageID, booking.GetId(), "Customer called")
	require.NoError(t, err)

	got, err := api.UpdateBay(t.Context(), b.GarageID, bay.GetId(), off, "is_active")
	require.NoError(t, err)
	assert.False(t, got.GetIsActive())

	none, err := api.ListBays(t.Context(), b.GarageID, false)
	require.NoError(t, err)
	assert.Empty(t, none, "inactive bays are listed only when asked")

	all, err := api.ListBays(t.Context(), b.GarageID, true)
	require.NoError(t, err)
	assert.Len(t, all, 1)

	// With no active bay the garage is back to one-slot bookings with no bay.
	plain := b.mustCreate(t, b.bookingOf(at(workingDay(wholeDay), 10, 0), b.LiftJobID))
	assert.Empty(t, plain.GetBayId())
	assert.True(t, plain.GetEndsAt().AsTime().Equal(at(workingDay(wholeDay), 11, 0)))
}

// Proposed scenario (E2E-BKG-057): converting a booking to a repair order gives
// every labor line the booking's technician.
func TestConvertingABookingCarriesItsTechnician(t *testing.T) {
	t.Parallel()

	b := newBays(t, "bkg057")
	bay := b.bay(t, "Lift 1", lift, 1)

	tech := b.AddStaff(t, "Technician")
	techID := tech.Session.GetUser().GetId()

	req := b.bookingOf(at(workingDay(wholeDay), 10, 0), b.LiftJobID)
	req.TechnicianId = &techID
	booking := b.mustCreate(t, req)

	converted, err := b.Owner.API.WithIdempotencyKey(uuid.NewString()).ConvertBooking(t.Context(), b.GarageID, booking.GetId(), toRepairOrder)
	require.NoError(t, err)

	order, err := b.Owner.API.GetRepairOrder(t.Context(), b.GarageID, converted.GetConvertedToId())
	require.NoError(t, err)
	require.NotEmpty(t, order.GetLines())

	for _, line := range order.GetLines() {
		assert.Equal(t, []string{techID}, line.GetAssignedTechnicianIds(), "the booking's technician does the work")
	}

	// A converted booking still holds its bay: it cannot be deactivated.
	_, err = b.Owner.API.UpdateBay(t.Context(), b.GarageID, bay.GetId(), &bookingv1.Bay{IsActive: false}, "is_active")
	fixture.RequireAPIError(t, err, http.StatusConflict, "BAY_IN_USE")
}

// Proposed scenario (E2E-BKG-058): the staff list of bookable jobs says the type of
// bay each job needs, so a client without catalogue.read can tell what a booking
// asks of the garage.
func TestTheBookableJobsSayTheirBayType(t *testing.T) {
	t.Parallel()

	b := newBays(t, "bkg058")

	jobs, err := b.Owner.API.ListBookableJobs(t.Context(), b.GarageID)
	require.NoError(t, err)

	got := map[string]commonv1.BayType{}
	for _, j := range jobs {
		got[j.GetId()] = j.GetBayType()
	}

	assert.Equal(t, lift, got[b.LiftJobID])
	assert.Equal(t, paintBay, got[b.PaintJob])
	assert.Equal(t, commonv1.BayType_BAY_TYPE_UNSPECIFIED, got[b.JobID], "a job with no bay type needs none")
}

// Proposed scenario (E2E-BKG-059): a booking is never in the way of its own move.
// With one lift, a booking of 09:00-11:00 holds it; the slot list does not offer
// 10:00, unless the list leaves that booking out, and the move to 10:00 is
// accepted and keeps the lift.
func TestABookingIsNotInTheWayOfItsOwnMove(t *testing.T) {
	t.Parallel()

	b := newBays(t, "bkg059")
	only := b.bay(t, "Lift 1", lift, 1)

	nine := at(workingDay(wholeDay), 9, 0)
	ten := nine.Add(time.Hour)

	booked := b.mustCreate(t, b.bookingOf(nine, b.LiftJobID))
	assert.Equal(t, only.GetId(), booked.GetBayId())

	offers := func(exclude string) bool {
		res, err := b.Owner.API.ListBookingSlotsLeavingOut(t.Context(), b.GarageID, dateOf(nine), next(nine), []string{b.LiftJobID}, exclude)
		require.NoError(t, err)

		for _, s := range res.GetData() {
			if s.GetStartsAt().AsTime().Equal(ten) {
				return s.GetTaken() < s.GetCapacity()
			}
		}

		return false
	}

	assert.False(t, offers(""), "the lift is held by the booking itself")
	assert.True(t, offers(booked.GetId()), "left out, 10:00 is free")

	moved, err := b.Owner.API.MoveBooking(t.Context(), b.GarageID, booked.GetId(), &bookingv1.MoveBookingRequest{StartsAt: timestamppb.New(ten)})
	require.NoError(t, err)
	assert.Equal(t, only.GetId(), moved.GetBayId())
	assert.True(t, moved.GetStartsAt().AsTime().Equal(ten))
}
