package domain_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
)

var hcm = time.FixedZone("ICT", 7*3600)

// day is a local date at midnight in the garage's zone.
func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, hcm) }

func starts(slots []domain.Slot) []string {
	out := make([]string, len(slots))
	for i, s := range slots {
		out[i] = s.StartsAt.In(hcm).Format("01-02 15:04")
	}

	return out
}

func shopHours() domain.Settings {
	s := domain.DefaultSettings("g-1")
	s.WorkingHours = domain.WorkingHours{
		time.Wednesday: {{Start: 8 * 60, End: 12 * 60}, {Start: 13*60 + 30, End: 17*60 + 30}},
		time.Thursday:  {{Start: 8 * 60, End: 12 * 60}},
	}
	s.MinLeadMinutes = 0

	return s
}

// 2026-12-02 is a Wednesday.
func query(s domain.Settings) domain.SlotQuery {
	return domain.SlotQuery{
		Settings: s, Location: hcm, From: day(2026, 12, 2), To: day(2026, 12, 3), Now: day(2026, 12, 1).Add(9 * time.Hour),
	}
}

func TestSlotsEveryStartThatFits(t *testing.T) {
	t.Parallel()

	got := domain.Slots(query(shopHours()))

	assert.Equal(t, []string{
		"12-02 08:00", "12-02 09:00", "12-02 10:00", "12-02 11:00", "12-02 13:30", "12-02 14:30", "12-02 15:30", "12-02 16:30",
	}, starts(got), "the last start of a range is the last that fits")
	assert.Equal(t, time.Hour, got[0].EndsAt.Sub(got[0].StartsAt))
}

func TestSlotsLongerThanAnHourDropTheStartThatDoesNotFit(t *testing.T) {
	t.Parallel()

	s := shopHours()
	s.SlotMinutes = 90

	got := domain.Slots(query(s))
	assert.Equal(t, []string{"12-02 08:00", "12-02 09:30", "12-02 13:30", "12-02 15:00"}, starts(got), "08:00 to 12:00 holds two 90-minute slots")
}

func TestSlotsOfALongBookingStartEverySlotAndMustFit(t *testing.T) {
	t.Parallel()

	q := query(shopHours())
	q.Span = 3 * time.Hour

	got := domain.Slots(q)
	assert.Equal(t, []string{"12-02 08:00", "12-02 09:00", "12-02 13:30", "12-02 14:30"}, starts(got), "the end must fit the working hours")
	assert.Equal(t, 3*time.Hour, got[0].EndsAt.Sub(got[0].StartsAt))
}

func TestSlotsSpanSeveralDaysAndSkipClosedOnes(t *testing.T) {
	t.Parallel()

	q := query(shopHours())
	q.To = day(2026, 12, 6) // Wednesday to Saturday: Friday and Saturday are closed

	got := starts(domain.Slots(q))
	assert.Len(t, got, 12)
	assert.Equal(t, "12-03 08:00", got[8], "Thursday follows Wednesday")
	assert.Equal(t, "12-03 11:00", got[11])
}

func TestSlotsSkipBlockedPeriods(t *testing.T) {
	t.Parallel()

	q := query(shopHours())
	q.Blocked = []domain.BlockedPeriod{{StartsAt: day(2026, 12, 2).Add(9*time.Hour + 30*time.Minute), EndsAt: day(2026, 12, 2).Add(14 * time.Hour)}}

	assert.Equal(t, []string{"12-02 08:00", "12-02 14:30", "12-02 15:30", "12-02 16:30"}, starts(domain.Slots(q)),
		"a slot that overlaps the period is dropped, one that ends as it starts is kept")

	q.Blocked = []domain.BlockedPeriod{{StartsAt: day(2026, 12, 2), EndsAt: day(2026, 12, 3)}}
	assert.Empty(t, domain.Slots(q), "a whole closed day")
}

func TestSlotsPastStartsAreNeverOffered(t *testing.T) {
	t.Parallel()

	q := query(shopHours())
	q.Now = day(2026, 12, 2).Add(10 * time.Hour)

	assert.Equal(t, []string{"12-02 10:00", "12-02 11:00", "12-02 13:30", "12-02 14:30", "12-02 15:30", "12-02 16:30"}, starts(domain.Slots(q)),
		"a start at this very minute is still offered")
}

func TestSlotsCustomersAreBoundByLeadTimeAndAdvance(t *testing.T) {
	t.Parallel()

	s := shopHours()
	s.MinLeadMinutes = 120
	s.MaxAdvanceDays = 30

	q := query(s)
	q.Customer = true
	q.Now = day(2026, 12, 2).Add(8 * time.Hour)

	assert.Equal(t, []string{"12-02 10:00", "12-02 11:00", "12-02 13:30", "12-02 14:30", "12-02 15:30", "12-02 16:30"}, starts(domain.Slots(q)),
		"nothing before now plus the lead time")

	q.Customer = false
	assert.Len(t, domain.Slots(q), 8, "staff are bound by neither, only by now")

	// A Wednesday 35 days ahead.
	q.From, q.To = day(2027, 1, 6), day(2027, 1, 7)
	assert.Len(t, domain.Slots(q), 8, "staff book as far ahead as they like")

	q.Customer = true
	assert.Empty(t, domain.Slots(q), "a customer cannot: the maximum advance is 30 days")

	// A Wednesday 28 days ahead is within it.
	q.From, q.To = day(2026, 12, 30), day(2026, 12, 31)
	assert.Len(t, domain.Slots(q), 8)
}

func TestFitsWorkingHours(t *testing.T) {
	t.Parallel()

	h := shopHours().WorkingHours
	at := func(hour, minute int) time.Time {
		return day(2026, 12, 2).Add(time.Duration(hour)*time.Hour + time.Duration(minute)*time.Minute)
	}

	assert.True(t, domain.FitsWorkingHours(h, hcm, at(8, 0), at(9, 0)))
	assert.True(t, domain.FitsWorkingHours(h, hcm, at(16, 30), at(17, 30)), "to the end of a range")
	assert.False(t, domain.FitsWorkingHours(h, hcm, at(17, 0), at(18, 0)), "past the end of the range")
	assert.False(t, domain.FitsWorkingHours(h, hcm, at(12, 0), at(13, 0)), "the lunch break")
	assert.False(t, domain.FitsWorkingHours(h, hcm, at(11, 30), at(13, 0)), "across the break")
	assert.False(t, domain.FitsWorkingHours(h, hcm, at(7, 0), at(8, 0)))
	assert.False(t, domain.FitsWorkingHours(h, hcm, at(8, 0).AddDate(0, 0, 2), at(9, 0).AddDate(0, 0, 2)), "a closed day")
}

func TestLocalDay(t *testing.T) {
	t.Parallel()

	late := time.Date(2026, 12, 2, 18, 30, 0, 0, time.UTC) // 01:30 on the 3rd in Vietnam
	assert.Equal(t, day(2026, 12, 3), domain.LocalDay(late, hcm))
}
