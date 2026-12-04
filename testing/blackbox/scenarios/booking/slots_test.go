package booking_test

import (
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	bookingv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/booking/v1"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/viettechno/vietgara-backend/testing/blackbox/client"
	"github.com/viettechno/vietgara-backend/testing/blackbox/fixture"
)

// Scenario: E2E-BKG-001: the owner sets hours and a capacity of 2 per slot; the
// slot list shows exactly the free places, and a third booking of a full slot
// is refused with BOOKING_SLOT_FULL, which lists the next free starts.
// docs: vietgara-docs/docs/en/05-Testing/E2E_Scenarios/19_Booking.md
func TestSlotListShowsExactlyTheFreePlaces(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg001")
	day := workingDay(0)

	settings, err := k.Owner.API.GetBookingSettings(ctx, k.GarageID)
	require.NoError(t, err)
	assert.True(t, settings.GetEnabled())
	assert.EqualValues(t, 2, settings.GetCapacityPerSlot())
	assert.EqualValues(t, 60, settings.GetSlotMinutes())
	assert.Equal(t, "Asia/Ho_Chi_Minh", settings.GetTimezone())
	require.Len(t, settings.GetWorkingHours(), 6, "Monday to Saturday")
	assert.Equal(t, bookingv1.Weekday_WEEKDAY_MONDAY, settings.GetWorkingHours()[0].GetWeekday())
	assert.Equal(t, "13:30", settings.GetWorkingHours()[0].GetRanges()[1].GetStart())

	first := k.mustBook(t, at(day, 10, 0))
	second := k.mustBook(t, at(day, 10, 0))
	assert.Equal(t, bookingv1.BookingStatus_BOOKING_STATUS_CONFIRMED, first.GetStatus(), "a manual booking starts confirmed")
	assert.Equal(t, bookingv1.BookingSource_BOOKING_SOURCE_STAFF, first.GetSource())
	assert.NotEqual(t, first.GetId(), second.GetId())

	res, err := k.Owner.API.ListBookingSlots(ctx, k.GarageID, dateOf(day), next(day))
	require.NoError(t, err)
	assert.Equal(t, []string{"08:00", "09:00", "10:00", "11:00", "13:30", "14:30", "15:30", "16:30"}, startsOf(res.GetData()))

	for _, s := range res.GetData() {
		assert.EqualValues(t, 2, s.GetCapacity())

		if s.GetStartsAt().AsTime().Equal(at(day, 10, 0)) {
			assert.EqualValues(t, 2, s.GetTaken(), "no free place at 10:00")
		} else {
			assert.Zero(t, s.GetTaken(), s.GetStartsAt().AsTime())
		}
	}

	_, err = k.book(t, k.Owner.API, at(day, 10, 0), false)
	fixture.RequireAPIError(t, err, http.StatusConflict, "BOOKING_SLOT_FULL")

	apiErr := client.AsAPIError(err)
	require.NotEmpty(t, apiErr.Details, "the refusal lists the next free starts")
	assert.Equal(t, "nextFreeStarts", apiErr.Details[0].Field)

	nextFree, parseErr := time.Parse(time.RFC3339, apiErr.Details[0].Issue)
	require.NoError(t, parseErr)
	assert.True(t, nextFree.Equal(at(day, 11, 0)), "the next free start is 11:00, got %s", nextFree.In(ict))
	assert.LessOrEqual(t, len(apiErr.Details), 5)

	assert.EqualValues(t, 2, k.slotAt(t, at(day, 10, 0)).GetTaken(), "the refused request took no place")
}

// Scenario: E2E-BKG-002 (partial): the staff slot list follows the working
// hours, the lunch break, the blocked periods and the slot length; staff are
// bound by neither the lead time nor the maximum advance (D11). The public slot
// list and its lead time and maximum advance are Release 14.1.
func TestSlotsFollowHoursBreaksBlockedPeriodsAndSlotLength(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg002")
	day := workingDay(1)

	// Starts every 60 minutes, none at the lunch break, the last start of a
	// range being the last that fits.
	res, err := k.Owner.API.ListBookingSlots(ctx, k.GarageID, dateOf(day), next(day))
	require.NoError(t, err)
	assert.Equal(t, []string{"08:00", "09:00", "10:00", "11:00", "13:30", "14:30", "15:30", "16:30"}, startsOf(res.GetData()))

	// With 90-minute slots a 08:00 to 12:00 range holds two.
	ninety := shopSettings("")
	ninety.Slug, ninety.SlotMinutes = k.GetSlug(t), 90
	k.saveSettings(t, ninety)

	res, err = k.Owner.API.ListBookingSlots(ctx, k.GarageID, dateOf(day), next(day))
	require.NoError(t, err)
	assert.Equal(t, []string{"08:00", "09:30", "13:30", "15:00"}, startsOf(res.GetData()))
	assert.Equal(t, 90*time.Minute, res.GetData()[0].GetEndsAt().AsTime().Sub(res.GetData()[0].GetStartsAt().AsTime()))

	k.saveSettings(t, shopSettings(k.GetSlug(t)))

	// A blocked period closes the day for new slots, until it is removed.
	period, err := k.Owner.API.CreateBlockedPeriod(ctx, k.GarageID, &bookingv1.BlockedPeriod{
		StartsAt: timestamppb.New(at(day, 0, 0)), EndsAt: timestamppb.New(at(day.AddDate(0, 0, 1), 0, 0)), Reason: "QA closed day",
	})
	require.NoError(t, err)
	assert.Equal(t, "QA closed day", period.GetReason())
	assert.NotEmpty(t, period.GetId())

	res, err = k.Owner.API.ListBookingSlots(ctx, k.GarageID, dateOf(day), next(day))
	require.NoError(t, err)
	assert.Empty(t, res.GetData(), "no slot on a blocked day")

	_, err = k.book(t, k.Owner.API, at(day, 10, 0), false)
	fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "VALIDATION_ERROR")

	// Only the afternoon: the blocked period shortens to the morning.
	shorter, err := k.Owner.API.UpdateBlockedPeriod(ctx, k.GarageID, period.GetId(), &bookingv1.BlockedPeriod{
		EndsAt: timestamppb.New(at(day, 12, 0)),
	}, "ends_at")
	require.NoError(t, err)
	assert.Equal(t, "QA closed day", shorter.GetReason(), "the other fields are kept")

	res, err = k.Owner.API.ListBookingSlots(ctx, k.GarageID, dateOf(day), next(day))
	require.NoError(t, err)
	assert.Equal(t, []string{"13:30", "14:30", "15:30", "16:30"}, startsOf(res.GetData()))

	listed, err := k.Owner.API.ListBlockedPeriods(ctx, k.GarageID, false)
	require.NoError(t, err)
	require.Len(t, listed, 1)

	require.NoError(t, k.Owner.API.DeleteBlockedPeriod(ctx, k.GarageID, period.GetId()))
	fixture.RequireAPIError(t, k.Owner.API.DeleteBlockedPeriod(ctx, k.GarageID, period.GetId()), http.StatusNotFound, "")

	listed, err = k.Owner.API.ListBlockedPeriods(ctx, k.GarageID, true)
	require.NoError(t, err)
	assert.Empty(t, listed)

	_, err = k.Owner.API.CreateBlockedPeriod(ctx, k.GarageID, &bookingv1.BlockedPeriod{
		StartsAt: timestamppb.New(at(day, 12, 0)), EndsAt: timestamppb.New(at(day, 12, 0)),
	})
	fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "VALIDATION_ERROR")

	// A day 31 days ahead, beyond the 30 days a customer may book: staff see
	// its slots and can book it.
	far := workingDay(0).AddDate(0, 0, 31)
	for far.Weekday() == time.Sunday {
		far = far.AddDate(0, 0, 1)
	}

	res, err = k.Owner.API.ListBookingSlots(ctx, k.GarageID, dateOf(far), next(far))
	require.NoError(t, err)
	require.NotEmpty(t, res.GetData(), "the maximum advance applies to customers only (D11)")
	assert.EqualValues(t, 2, res.GetData()[0].GetCapacity())
	assert.Zero(t, res.GetData()[0].GetTaken())

	_, err = k.book(t, k.Owner.API, at(far, 10, 0), false)
	require.NoError(t, err)

	// A slot already past is not offered.
	today := localDay(0)
	res, err = k.Owner.API.ListBookingSlots(ctx, k.GarageID, dateOf(today), next(today))
	require.NoError(t, err)

	for _, s := range res.GetData() {
		assert.False(t, s.GetStartsAt().AsTime().Before(time.Now().Add(-time.Second)), "past start %s", s.GetStartsAt().AsTime())
	}
}

// GetSlug reads the slug the kit saved, so a test can save the settings again.
func (k *kit) GetSlug(t *testing.T) string {
	t.Helper()

	s, err := k.Owner.API.GetBookingSettings(t.Context(), k.GarageID)
	require.NoError(t, err)

	return s.GetSlug()
}

// Scenario: E2E-BKG-002 (partial): the range of a slot request is at most 14
// days; a range that is not a date, runs backwards or is longer is refused.
func TestSlotRangeIsBounded(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg002-range")
	from := workingDay(0)

	_, err := k.Owner.API.ListBookingSlots(ctx, k.GarageID, dateOf(from), dateOf(from.AddDate(0, 0, 14)))
	require.NoError(t, err, "14 days are allowed")

	for name, to := range map[string]string{
		"15 days":    dateOf(from.AddDate(0, 0, 15)),
		"no days":    dateOf(from),
		"backwards":  dateOf(from.AddDate(0, 0, -1)),
		"not a date": "next week",
	} {
		_, err = k.Owner.API.ListBookingSlots(ctx, k.GarageID, dateOf(from), to)
		fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "VALIDATION_ERROR")
		assert.NotEmpty(t, name)
	}
}

// Scenario: E2E-BKG-003 (partial): two concurrent requests for the last place
// produce one booking and one BOOKING_SLOT_FULL refusal, whichever is first;
// the refused request leaves no booking behind. Here both requests are staff
// bookings; the two visitors of the public page are Release 14.1.
func TestTwoConcurrentRequestsForTheLastPlace(t *testing.T) {
	t.Parallel()

	k := newKit(t, "bkg003")
	day := workingDay(0)

	for _, slot := range []time.Time{at(day, 10, 0), at(day, 11, 0), at(day, 13, 30), at(day, 14, 30), at(day, 15, 30)} {
		k.mustBook(t, slot) // the first of the two places

		var created, refused atomic.Int32

		attempt := func() {
			_, err := k.book(t, k.Owner.API, slot, false)

			switch apiErr := client.AsAPIError(err); {
			case err == nil:
				created.Add(1)
			case apiErr != nil && apiErr.Status == http.StatusConflict && apiErr.Code == "BOOKING_SLOT_FULL":
				refused.Add(1)
			default:
				t.Errorf("unexpected answer: %v", err)
			}
		}

		race(attempt, attempt)

		assert.EqualValues(t, 1, created.Load(), "one booking is created for the last place at %s", slot.In(ict).Format("15:04"))
		assert.EqualValues(t, 1, refused.Load(), "one request is refused at %s", slot.In(ict).Format("15:04"))
		assert.EqualValues(t, 2, k.slotAt(t, slot).GetTaken(), "never more than the capacity")
	}

	list, err := k.Owner.API.ListBookings(t.Context(), k.GarageID, dateOf(day), next(day), bookingv1.BookingStatus_BOOKING_STATUS_UNSPECIFIED)
	require.NoError(t, err)
	assert.Len(t, list.GetData(), 10, "two bookings in each of the five slots, and no more")
}

// Scenario: E2E-BKG-004: changing the settings keeps an existing booking, which
// shows a warning when it falls outside the new hours.
func TestChangingTheSettingsKeepsExistingBookings(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg004")
	day := workingDay(0)
	booking := k.mustBook(t, at(day, 16, 30)) // 16:30 to 17:30, inside the hours

	got, err := k.Owner.API.GetBooking(ctx, k.GarageID, booking.GetId())
	require.NoError(t, err)
	assert.False(t, got.GetOutsideWorkingHours())

	shorter := shopSettings(k.GetSlug(t))
	for _, d := range shorter.GetWorkingHours() {
		d.Ranges[1].End = "16:00"
	}

	saved := k.saveSettings(t, shorter)
	assert.Equal(t, "16:00", saved.GetWorkingHours()[0].GetRanges()[1].GetEnd())

	got, err = k.Owner.API.GetBooking(ctx, k.GarageID, booking.GetId())
	require.NoError(t, err)
	assert.Equal(t, bookingv1.BookingStatus_BOOKING_STATUS_CONFIRMED, got.GetStatus(), "it was not cancelled")
	assert.True(t, got.GetStartsAt().AsTime().Equal(at(day, 16, 30)), "or moved")
	assert.True(t, got.GetOutsideWorkingHours(), "it shows the warning badge")

	list, err := k.Owner.API.ListBookings(ctx, k.GarageID, dateOf(day), next(day), bookingv1.BookingStatus_BOOKING_STATUS_UNSPECIFIED)
	require.NoError(t, err)
	require.Len(t, list.GetData(), 1)
	assert.True(t, list.GetData()[0].GetOutsideWorkingHours())

	assert.Nil(t, k.slotAt(t, at(day, 16, 30)), "the start is no longer offered")
}

// The settings are replaced whole: a request that leaves a switch out is
// refused, and a slug another garage uses is taken.
func TestSettingsAreValidatedAndTheSlugIsUnique(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg001-settings")
	other := newKit(t, "bkg001-other")

	for name, mutate := range map[string]func(*bookingv1.BookingSettings){
		"no switch":           func(s *bookingv1.BookingSettings) { s.Enabled = nil },
		"a slot of 10":        func(s *bookingv1.BookingSettings) { s.SlotMinutes = 10 },
		"capacity 51":         func(s *bookingv1.BookingSettings) { s.CapacityPerSlot = 51 },
		"advance 181":         func(s *bookingv1.BookingSettings) { s.MaxAdvanceDays = 181 },
		"a slug with a space": func(s *bookingv1.BookingSettings) { s.Slug = "my garage" },
		"overlapping ranges": func(s *bookingv1.BookingSettings) {
			s.WorkingHours[0].Ranges = []*bookingv1.TimeRange{{Start: "08:00", End: "12:00"}, {Start: "11:00", End: "13:00"}}
		},
		"a range that ends before it starts": func(s *bookingv1.BookingSettings) {
			s.WorkingHours[0].Ranges = []*bookingv1.TimeRange{{Start: "12:00", End: "08:00"}}
		},
		"a weekday twice": func(s *bookingv1.BookingSettings) { s.WorkingHours = append(s.WorkingHours, s.WorkingHours[0]) },
	} {
		s := shopSettings("")
		s.Slug = k.GetSlug(t)
		mutate(s)

		_, err := k.Owner.API.UpdateBookingSettings(ctx, k.GarageID, s)
		fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "VALIDATION_ERROR")
		assert.NotEmpty(t, name)
	}

	taken := shopSettings(other.GetSlug(t))
	_, err := k.Owner.API.UpdateBookingSettings(ctx, k.GarageID, taken)
	fixture.RequireAPIError(t, err, http.StatusConflict, "ALREADY_EXISTS")

	suffix := uuid.NewString()[:8]
	saved, err := k.Owner.API.UpdateBookingSettings(ctx, k.GarageID, shopSettings("QA-Mixed-"+suffix))
	require.NoError(t, err)
	assert.Equal(t, "qa-mixed-"+suffix, saved.GetSlug(), "a slug is stored in lower case")

	closed := shopSettings("")
	closed.WorkingHours = nil
	saved, err = k.Owner.API.UpdateBookingSettings(ctx, k.GarageID, closed)
	require.NoError(t, err, "no hours and no slug: the garage is closed")
	assert.Empty(t, saved.GetSlug())
	assert.Empty(t, saved.GetWorkingHours())
}
