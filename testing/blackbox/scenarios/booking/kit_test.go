// Package booking_test runs booking: the staff side (Release 14.0, FR-BKG-01,
// 02, 05: the settings, the slots computed from them, manual bookings under the
// lock of the day, the lifecycle actions staff have, the calendar, the plan
// feature and the permissions) and the public page (Release 14.1, FR-BKG-04, 08,
// 10, 11: the booking by a visitor, its code, the limits, the captcha, the
// matching of the customer, the manage page, the photos and the owner's chain
// page), and the lifecycle (Release 14.2, FR-BKG-06, 07, 11: the customer's move
// and cancel, the reminders, the no-shows, the conversion to a quote or a repair
// order and the visit status).
package booking_test

import (
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	bookingv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/booking/v1"
	cataloguev1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/catalogue/v1"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/viettechno/vietgara-backend/testing/blackbox/client"
	"github.com/viettechno/vietgara-backend/testing/blackbox/fixture"
)

// ict is the garage's time zone (Asia/Ho_Chi_Minh has no daylight saving).
var ict = time.FixedZone("ICT", 7*3600)

// localDay is midnight of the day offset days from today, in the garage's zone.
func localDay(offset int) time.Time {
	now := time.Now().In(ict)

	return time.Date(now.Year(), now.Month(), now.Day()+offset, 0, 0, 0, 0, ict)
}

// workingDay is midnight of the first day from tomorrow on (plus skip days of
// working days) that is not a Sunday, which the shop's hours leave closed.
func workingDay(skip int) time.Time {
	day := localDay(1)

	for left := skip; ; day = day.AddDate(0, 0, 1) {
		if day.Weekday() == time.Sunday {
			continue
		}

		if left == 0 {
			return day
		}

		left--
	}
}

// at is a clock time on a local day.
func at(day time.Time, hour, minute int) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, ict)
}

func dateOf(day time.Time) string { return day.Format(time.DateOnly) }

// next is the day after day, as the exclusive end of a one-day range.
func next(day time.Time) string { return dateOf(day.AddDate(0, 0, 1)) }

// shopSettings are the booking settings S1 of the scenarios: Monday to
// Saturday 08:00 to 12:00 and 13:30 to 17:30, slots of an hour, two places each.
func shopSettings(slug string) *bookingv1.BookingSettings {
	enabled, no, lead, window := true, false, int32(120), int32(120)

	var hours []*bookingv1.WorkingDay

	for _, d := range []bookingv1.Weekday{
		bookingv1.Weekday_WEEKDAY_MONDAY, bookingv1.Weekday_WEEKDAY_TUESDAY, bookingv1.Weekday_WEEKDAY_WEDNESDAY,
		bookingv1.Weekday_WEEKDAY_THURSDAY, bookingv1.Weekday_WEEKDAY_FRIDAY, bookingv1.Weekday_WEEKDAY_SATURDAY,
	} {
		hours = append(hours, &bookingv1.WorkingDay{Weekday: d, Ranges: []*bookingv1.TimeRange{
			{Start: "08:00", End: "12:00"}, {Start: "13:30", End: "17:30"},
		}})
	}

	return &bookingv1.BookingSettings{
		Enabled: &enabled, Slug: slug, WorkingHours: hours, SlotMinutes: 60, CapacityPerSlot: 2, MinLeadMinutes: &lead,
		MaxAdvanceDays: 30, CancelWindowMinutes: &window, AutoConfirm: &no, ManualAfterNoShows: &no,
	}
}

// kit is a business whose garage takes bookings, with one job in its catalogue.
type kit struct {
	*fixture.Business

	JobID string
	// Slug is the address of the garage's public page.
	Slug string
}

// newKit builds the garage, its customer and vehicle, one job, and saves the
// shop settings with a slug of its own.
func newKit(t *testing.T, label string) *kit {
	t.Helper()

	b := fixture.NewBusiness(t, label)

	job, err := b.Owner.API.CreateJob(t.Context(), b.GarageID, &cataloguev1.Job{Name: "QA Wheel alignment " + label, LaborPrice: 200000, DurationMinutes: 60})
	require.NoError(t, err)

	k := &kit{Business: b, JobID: job.GetId(), Slug: "qa-" + uuid.NewString()[:13]}
	k.saveSettings(t, shopSettings(k.Slug))

	return k
}

func (k *kit) saveSettings(t *testing.T, s *bookingv1.BookingSettings) *bookingv1.BookingSettings {
	t.Helper()

	saved, err := k.Owner.API.UpdateBookingSettings(t.Context(), k.GarageID, s)
	require.NoError(t, err)

	return saved
}

// request is a manual booking of the kit's customer and vehicle at start.
func (k *kit) request(start time.Time, overbook bool) *bookingv1.CreateBookingRequest {
	return &bookingv1.CreateBookingRequest{
		CustomerId: k.CustomerID, VehicleId: k.VehicleID, JobIds: []string{k.JobID}, StartsAt: timestamppb.New(start), Overbook: overbook,
		Description: "Pulls to the left",
	}
}

// book makes a manual booking as api, with a fresh Idempotency-Key.
func (k *kit) book(t *testing.T, api *client.Client, start time.Time, overbook bool) (*bookingv1.Booking, error) {
	t.Helper()

	return api.WithIdempotencyKey(uuid.NewString()).CreateBooking(t.Context(), k.GarageID, k.request(start, overbook))
}

// mustBook is book that must succeed.
func (k *kit) mustBook(t *testing.T, start time.Time) *bookingv1.Booking {
	t.Helper()

	b, err := k.book(t, k.Owner.API, start, false)
	require.NoError(t, err)

	return b
}

// slotAt returns the slot of the garage that starts at start, from the staff
// slot list of its day.
func (k *kit) slotAt(t *testing.T, start time.Time) *bookingv1.BookingSlot {
	t.Helper()

	day := start.In(ict)
	res, err := k.Owner.API.ListBookingSlots(t.Context(), k.GarageID, dateOf(day), next(day))
	require.NoError(t, err)

	for _, s := range res.GetData() {
		if s.GetStartsAt().AsTime().Equal(start) {
			return s
		}
	}

	return nil
}

// startsOf lists the clock times ("15:04") of the slots in ict.
func startsOf(slots []*bookingv1.BookingSlot) []string {
	out := make([]string, len(slots))
	for i, s := range slots {
		out[i] = s.GetStartsAt().AsTime().In(ict).Format("15:04")
	}

	return out
}

// race runs the functions at the same moment and waits for all of them.
func race(fns ...func()) {
	var (
		wg    sync.WaitGroup
		start = make(chan struct{})
	)

	for _, fn := range fns {
		wg.Go(func() {
			<-start
			fn()
		})
	}

	close(start)
	wg.Wait()
}
