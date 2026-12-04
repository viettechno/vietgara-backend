package domain_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
)

func validSettings() domain.Settings {
	s := domain.DefaultSettings("g-1")
	s.WorkingHours = domain.WorkingHours{time.Monday: {{Start: 8 * 60, End: 12 * 60}}}

	return s
}

func fieldOf(t *testing.T, err error) *domain.FieldError {
	t.Helper()

	var fe *domain.FieldError

	require.ErrorAs(t, err, &fe)

	return fe
}

func TestDefaultSettings(t *testing.T) {
	t.Parallel()

	s := domain.DefaultSettings("g-1")
	assert.False(t, s.Enabled)
	assert.Empty(t, s.Slug)
	assert.Empty(t, s.WorkingHours)
	assert.Equal(t, 60, s.SlotMinutes)
	assert.Equal(t, 2, s.CapacityPerSlot)
	assert.Equal(t, 120, s.MinLeadMinutes)
	assert.Equal(t, 30, s.MaxAdvanceDays)
	assert.Equal(t, 120, s.CancelWindowMinutes)
	assert.False(t, s.AutoConfirm)
	assert.False(t, s.ManualAfterNoShows)

	got, err := s.Normalize()
	require.NoError(t, err, "the defaults are valid")
	assert.Equal(t, s.SlotMinutes, got.SlotMinutes)
}

func TestSettingsNormalize(t *testing.T) {
	t.Parallel()

	s := validSettings()
	s.Slug = "  QA-Gara-1  "
	s.WorkingHours = domain.WorkingHours{
		time.Monday:  {{Start: 13 * 60, End: 17 * 60}, {Start: 8 * 60, End: 12 * 60}},
		time.Tuesday: {},
	}

	got, err := s.Normalize()
	require.NoError(t, err)
	assert.Equal(t, "qa-gara-1", got.Slug, "the slug is lower-cased and trimmed")
	assert.Equal(t, []domain.TimeRange{{Start: 480, End: 720}, {Start: 780, End: 1020}}, got.WorkingHours[time.Monday], "ranges are sorted")
	assert.NotContains(t, got.WorkingHours, time.Tuesday, "a day with no range is closed")

	closing := validSettings()
	closing.WorkingHours = domain.WorkingHours{time.Friday: {{Start: 0, End: 24 * 60}}}
	_, err = closing.Normalize()
	require.NoError(t, err, "a range may end at 24:00")
}

func TestSettingsNormalizeRefuses(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		mutate func(*domain.Settings)
		field  string
	}{
		"a slug with a bad character": {func(s *domain.Settings) { s.Slug = "qa gara" }, "settings.slug"},
		"a slug too short":            {func(s *domain.Settings) { s.Slug = "ab" }, "settings.slug"},
		"a slug too long":             {func(s *domain.Settings) { s.Slug = strings.Repeat("a", 61) }, "settings.slug"},
		"a slot too short":            {func(s *domain.Settings) { s.SlotMinutes = 14 }, "settings.slotMinutes"},
		"a slot too long":             {func(s *domain.Settings) { s.SlotMinutes = 241 }, "settings.slotMinutes"},
		"no capacity":                 {func(s *domain.Settings) { s.CapacityPerSlot = 0 }, "settings.capacityPerSlot"},
		"too much capacity":           {func(s *domain.Settings) { s.CapacityPerSlot = 51 }, "settings.capacityPerSlot"},
		"a negative lead time":        {func(s *domain.Settings) { s.MinLeadMinutes = -1 }, "settings.minLeadMinutes"},
		"a lead time too long":        {func(s *domain.Settings) { s.MinLeadMinutes = 10081 }, "settings.minLeadMinutes"},
		"no advance days":             {func(s *domain.Settings) { s.MaxAdvanceDays = 0 }, "settings.maxAdvanceDays"},
		"too many advance days":       {func(s *domain.Settings) { s.MaxAdvanceDays = 181 }, "settings.maxAdvanceDays"},
		"a negative cancel window":    {func(s *domain.Settings) { s.CancelWindowMinutes = -1 }, "settings.cancelWindowMinutes"},
		"a cancel window too long":    {func(s *domain.Settings) { s.CancelWindowMinutes = 10081 }, "settings.cancelWindowMinutes"},
		"a range that ends first": {func(s *domain.Settings) {
			s.WorkingHours = domain.WorkingHours{time.Monday: {{Start: 600, End: 600}}}
		}, "settings.workingHours"},
		"a range past 24:00": {func(s *domain.Settings) {
			s.WorkingHours = domain.WorkingHours{time.Monday: {{Start: 600, End: 1441}}}
		}, "settings.workingHours"},
		"a range before 00:00": {func(s *domain.Settings) {
			s.WorkingHours = domain.WorkingHours{time.Monday: {{Start: -1, End: 60}}}
		}, "settings.workingHours"},
		"overlapping ranges": {func(s *domain.Settings) {
			s.WorkingHours = domain.WorkingHours{time.Monday: {{Start: 480, End: 720}, {Start: 700, End: 900}}}
		}, "settings.workingHours"},
		"too many ranges": {func(s *domain.Settings) {
			var ranges []domain.TimeRange
			for i := range 7 {
				ranges = append(ranges, domain.TimeRange{Start: i * 100, End: i*100 + 50})
			}

			s.WorkingHours = domain.WorkingHours{time.Monday: ranges}
		}, "settings.workingHours"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := validSettings()
			tc.mutate(&s)

			_, err := s.Normalize()
			assert.Equal(t, tc.field, fieldOf(t, err).Field)
		})
	}
}

func TestClock(t *testing.T) {
	t.Parallel()

	for in, want := range map[string]int{"00:00": 0, "08:30": 510, "24:00": 1440, "23:59": 1439} {
		got, err := domain.ParseClock(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}

	for _, in := range []string{"", "8:30", "08:5", "0830", "ab:cd", "25:00", "24:30", "12:60", "-1:00", "+9:+0", "+1:30", "0 :30"} {
		_, err := domain.ParseClock(in)
		require.Error(t, err, in)
		assert.Equal(t, "settings.workingHours", fieldOf(t, err).Field)
	}

	got, err := domain.ParseClock(" 08:30 ")
	require.NoError(t, err, "spaces around a time are ignored")
	assert.Equal(t, 510, got)

	assert.Equal(t, "08:05", domain.FormatClock(485))
	assert.Equal(t, "24:00", domain.FormatClock(1440))
}

func TestWeekdayNumbers(t *testing.T) {
	t.Parallel()

	for iso, day := range map[int]time.Weekday{1: time.Monday, 6: time.Saturday, 7: time.Sunday} {
		assert.Equal(t, iso, domain.ISOWeekday(day))
		assert.Equal(t, day, domain.FromISOWeekday(iso))
	}
}

func TestWorkingHoursJSON(t *testing.T) {
	t.Parallel()

	h := domain.WorkingHours{
		time.Monday: {{Start: 480, End: 720}, {Start: 810, End: 1050}},
		time.Sunday: {{Start: 0, End: 1440}},
	}

	data, err := json.Marshal(h)
	require.NoError(t, err)
	assert.JSONEq(t, `{"1":[{"start":"08:00","end":"12:00"},{"start":"13:30","end":"17:30"}],"7":[{"start":"00:00","end":"24:00"}]}`, string(data))

	var back domain.WorkingHours

	require.NoError(t, json.Unmarshal(data, &back))
	assert.Equal(t, h, back)

	for _, bad := range []string{`[]`, `{"8":[]}`, `{"x":[]}`, `{"1":[{"start":"zz","end":"12:00"}]}`, `{"1":[{"start":"08:00","end":"zz"}]}`} {
		var out domain.WorkingHours

		require.Error(t, json.Unmarshal([]byte(bad), &out), bad)
	}
}

func TestBlockedPeriod(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	p := domain.BlockedPeriod{StartsAt: start, EndsAt: start.Add(24 * time.Hour), Reason: "  Christmas  "}
	require.NoError(t, p.Normalize())
	assert.Equal(t, "Christmas", p.Reason)

	assert.True(t, p.Overlaps(start.Add(time.Hour), start.Add(2*time.Hour)))
	assert.True(t, p.Overlaps(start.Add(-time.Hour), start.Add(time.Hour)), "a slot that starts before and runs into it")
	assert.False(t, p.Overlaps(start.Add(-time.Hour), start), "a slot that ends as the period starts")
	assert.False(t, p.Overlaps(p.EndsAt, p.EndsAt.Add(time.Hour)), "a slot that starts as the period ends")

	for name, tc := range map[string]struct {
		p     domain.BlockedPeriod
		field string
	}{
		"no start":      {domain.BlockedPeriod{EndsAt: start}, "period.startsAt"},
		"no end":        {domain.BlockedPeriod{StartsAt: start}, "period.endsAt"},
		"end not after": {domain.BlockedPeriod{StartsAt: start, EndsAt: start}, "period.endsAt"},
		"long reason":   {domain.BlockedPeriod{StartsAt: start, EndsAt: start.Add(time.Hour), Reason: strings.Repeat("x", 201)}, "period.reason"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.field, fieldOf(t, tc.p.Normalize()).Field)
		})
	}
}
