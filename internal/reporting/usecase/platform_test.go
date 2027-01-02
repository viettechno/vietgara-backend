package usecase_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/reporting/usecase"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

type call struct {
	period   usecase.Period
	from, to string
}

// fakeStats answers one bucket per call and records the calls.
type fakeStats struct {
	calls  []call
	funnel []call
	page   []int
	n      int32
}

func (f *fakeStats) record(period usecase.Period, from, to time.Time) {
	f.calls = append(f.calls, call{period, from.Format(time.DateOnly), to.Format(time.DateOnly)})
	f.n++
}

func (f *fakeStats) Signups(_ context.Context, period usecase.Period, from, to time.Time) ([]usecase.Bucket[usecase.SignupFigures], error) {
	f.record(period, from, to)

	return []usecase.Bucket[usecase.SignupFigures]{{Start: from, Figures: usecase.SignupFigures{NewUsers: f.n}}}, nil
}

func (f *fakeStats) Licenses(_ context.Context, period usecase.Period, from, to time.Time) ([]usecase.Bucket[usecase.LicenseFigures], error) {
	f.record(period, from, to)

	return []usecase.Bucket[usecase.LicenseFigures]{{Start: from}}, nil
}

func (f *fakeStats) Activity(_ context.Context, period usecase.Period, from, to time.Time) ([]usecase.Bucket[usecase.ActivityFigures], error) {
	f.record(period, from, to)

	return []usecase.Bucket[usecase.ActivityFigures]{{Start: from, Figures: usecase.ActivityFigures{ActiveGarages: 7, ActiveUsers: 5}}}, nil
}

func (f *fakeStats) Funnel(_ context.Context, from, to time.Time) (usecase.SignupFunnel, error) {
	f.funnel = append(f.funnel, call{"", from.Format(time.DateOnly), to.Format(time.DateOnly)})

	return usecase.SignupFunnel{SignedUp: 4, Verified: 3}, nil
}

func (f *fakeStats) GaragesAtRisk(_ context.Context, limit, offset int) ([]usecase.GarageAtRisk, int, error) {
	f.page = []int{limit, offset}

	return []usecase.GarageAtRisk{{GarageID: "g1", Reason: usecase.GarageRiskInactive}}, 41, nil
}

func (f *fakeStats) SubscriptionsNow(context.Context) ([]usecase.PlanSubscriptions, error) {
	return []usecase.PlanSubscriptions{{PlanCode: "starter", Status: "active", Count: 2}}, nil
}

// TestPlatformStatsRanges checks the range rules and the period before
// (LLD PA4, PA5): the buckets, then the totals, then the totals before.
func TestPlatformStatsRanges(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		period   usecase.Period
		from, to string
		want     []call
	}{
		{
			name: "seven days", period: usecase.PeriodDay, from: "2027-01-01", to: "2027-01-08",
			want: []call{{usecase.PeriodDay, "2027-01-01", "2027-01-08"}, {usecase.PeriodAll, "2027-01-01", "2027-01-08"}, {usecase.PeriodAll, "2026-12-25", "2027-01-01"}},
		},
		{
			name: "this month so far against the same days before", period: usecase.PeriodMonth, from: "2027-01-01", to: "2027-01-04",
			want: []call{{usecase.PeriodMonth, "2027-01-01", "2027-01-04"}, {usecase.PeriodAll, "2027-01-01", "2027-01-04"}, {usecase.PeriodAll, "2026-12-01", "2026-12-04"}},
		},
		{
			name: "this month on March 30 against all of February", period: usecase.PeriodMonth, from: "2027-03-01", to: "2027-03-31",
			want: []call{{usecase.PeriodMonth, "2027-03-01", "2027-03-31"}, {usecase.PeriodAll, "2027-03-01", "2027-03-31"}, {usecase.PeriodAll, "2027-02-01", "2027-03-01"}},
		},
		{
			name: "the last days of March against the end of February", period: usecase.PeriodMonth, from: "2027-03-30", to: "2027-04-01",
			want: []call{{usecase.PeriodMonth, "2027-03-30", "2027-04-01"}, {usecase.PeriodAll, "2027-03-30", "2027-04-01"}, {usecase.PeriodAll, "2027-02-28", "2027-03-01"}},
		},
		{
			name: "this year so far on a leap day", period: usecase.PeriodYear, from: "2028-01-01", to: "2028-03-01",
			want: []call{{usecase.PeriodYear, "2028-01-01", "2028-03-01"}, {usecase.PeriodAll, "2028-01-01", "2028-03-01"}, {usecase.PeriodAll, "2027-01-01", "2027-03-01"}},
		},
		{
			name: "from a leap day", period: usecase.PeriodYear, from: "2028-02-29", to: "2028-03-02",
			want: []call{{usecase.PeriodYear, "2028-02-29", "2028-03-02"}, {usecase.PeriodAll, "2028-02-29", "2028-03-02"}, {usecase.PeriodAll, "2027-02-28", "2027-03-02"}},
		},
		{
			name: "a year by month", period: usecase.PeriodMonth, from: "2026-01-01", to: "2027-01-01",
			want: []call{{usecase.PeriodMonth, "2026-01-01", "2027-01-01"}, {usecase.PeriodAll, "2026-01-01", "2027-01-01"}, {usecase.PeriodAll, "2025-01-01", "2026-01-01"}},
		},
		{
			name: "this week so far against the same days of the week before", period: usecase.PeriodWeek, from: "2027-01-04", to: "2027-01-07",
			want: []call{{usecase.PeriodWeek, "2027-01-04", "2027-01-07"}, {usecase.PeriodAll, "2027-01-04", "2027-01-07"}, {usecase.PeriodAll, "2026-12-28", "2026-12-31"}},
		},
		{
			name: "a range over two weeks moves back two weeks", period: usecase.PeriodWeek, from: "2027-01-06", to: "2027-01-14",
			want: []call{{usecase.PeriodWeek, "2027-01-06", "2027-01-14"}, {usecase.PeriodAll, "2027-01-06", "2027-01-14"}, {usecase.PeriodAll, "2026-12-23", "2026-12-31"}},
		},
		{
			name: "two years", period: usecase.PeriodYear, from: "2025-01-01", to: "2027-01-01",
			want: []call{{usecase.PeriodYear, "2025-01-01", "2027-01-01"}, {usecase.PeriodAll, "2025-01-01", "2027-01-01"}, {usecase.PeriodAll, "2023-01-01", "2025-01-01"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fake := &fakeStats{}
			uc := usecase.NewPlatformStatsUseCase(fake, time.Now)

			stats, err := uc.Signups(t.Context(), usecase.StatsRequest{Period: tc.period, From: date(tc.from), To: date(tc.to)})
			require.NoError(t, err)
			assert.Equal(t, tc.want, fake.calls)
			assert.Equal(t, int32(2), stats.Totals.NewUsers)
			assert.Equal(t, int32(3), stats.Previous.NewUsers)
		})
	}
}

func TestPlatformStatsRefusesBadRanges(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		period   usecase.Period
		from, to string
	}{
		{"from after to", usecase.PeriodDay, "2027-01-02", "2027-01-01"},
		{"an empty range", usecase.PeriodDay, "2027-01-01", "2027-01-01"},
		{"367 days", usecase.PeriodDay, "2026-01-01", "2027-01-03"},
		{"121 months", usecase.PeriodMonth, "2017-01-01", "2027-01-02"},
		{"157 weeks", usecase.PeriodWeek, "2024-01-01", "2026-12-29"},
		{"21 years", usecase.PeriodYear, "2006-01-01", "2027-01-01"},
		{"no period", "", "2027-01-01", "2027-01-02"},
		{"the internal period", usecase.PeriodAll, "2027-01-01", "2027-01-02"},
		{"quarters", usecase.PeriodQuarter, "2027-01-01", "2027-04-01"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fake := &fakeStats{}
			_, err := usecase.NewPlatformStatsUseCase(fake, time.Now).
				Signups(t.Context(), usecase.StatsRequest{Period: tc.period, From: date(tc.from), To: date(tc.to)})

			assertAppError(t, err, apperror.CodeInvalidArgument)
			assert.Equal(t, apperror.ReasonValidation, apperror.ReasonOf(err))
			assert.Empty(t, fake.calls)
		})
	}

	// The longest ranges are allowed.
	for _, tc := range []struct {
		period   usecase.Period
		from, to string
	}{
		{usecase.PeriodDay, "2026-01-01", "2027-01-02"},
		{usecase.PeriodWeek, "2024-01-01", "2026-12-28"},
		{usecase.PeriodMonth, "2017-01-01", "2027-01-01"},
		{usecase.PeriodYear, "2007-01-01", "2027-01-01"},
	} {
		_, err := usecase.NewPlatformStatsUseCase(&fakeStats{}, time.Now).
			Signups(t.Context(), usecase.StatsRequest{Period: tc.period, From: date(tc.from), To: date(tc.to)})
		require.NoError(t, err, tc.period)
	}
}

// TestPlatformActivityNow counts the garages active in the 30 days up to today
// in Vietnam, whatever the range asked for.
func TestPlatformActivityNow(t *testing.T) {
	t.Parallel()

	fake := &fakeStats{}
	// 18:00 UTC on 2 January is already 3 January in Vietnam.
	now := func() time.Time { return time.Date(2027, 1, 2, 18, 0, 0, 0, time.UTC) }

	stats, err := usecase.NewPlatformStatsUseCase(fake, now).
		Activity(t.Context(), usecase.StatsRequest{Period: usecase.PeriodDay, From: date("2026-06-01"), To: date("2026-06-02")})
	require.NoError(t, err)
	assert.Equal(t, call{usecase.PeriodAll, "2026-12-05", "2027-01-04"}, fake.calls[len(fake.calls)-2])
	assert.Equal(t, call{usecase.PeriodAll, "2026-12-28", "2027-01-04"}, fake.calls[len(fake.calls)-1])
	assert.Equal(t, int32(7), stats.ActiveGaragesNow)
	assert.Equal(t, int32(5), stats.ActiveUsersNow)

	licenses, err := usecase.NewPlatformStatsUseCase(fake, now).
		Licenses(t.Context(), usecase.StatsRequest{Period: usecase.PeriodDay, From: date("2026-06-01"), To: date("2026-06-02")})
	require.NoError(t, err)
	assert.Equal(t, []usecase.PlanSubscriptions{{PlanCode: "starter", Status: "active", Count: 2}}, licenses.SubscriptionsNow)
}

func TestLabel(t *testing.T) {
	t.Parallel()

	start := date("2027-08-01")
	assert.Equal(t, "2027-08-01", usecase.Label(usecase.PeriodDay, start))
	assert.Equal(t, "2027-08", usecase.Label(usecase.PeriodMonth, start))
	assert.Equal(t, "2027-Q3", usecase.Label(usecase.PeriodQuarter, start))
	assert.Equal(t, "2027", usecase.Label(usecase.PeriodYear, start))
	// ISO weeks: 28 December 2026 is in week 53 of 2026, 4 January 2027 in week 1.
	assert.Equal(t, "2026-W53", usecase.Label(usecase.PeriodWeek, date("2026-12-28")))
	assert.Equal(t, "2027-W01", usecase.Label(usecase.PeriodWeek, date("2027-01-04")))
}

// TestPlatformSignupFunnel reads the funnel over the range asked for.
func TestPlatformSignupFunnel(t *testing.T) {
	t.Parallel()

	fake := &fakeStats{}
	stats, err := usecase.NewPlatformStatsUseCase(fake, time.Now).
		Signups(t.Context(), usecase.StatsRequest{Period: usecase.PeriodDay, From: date("2027-01-01"), To: date("2027-01-08")})
	require.NoError(t, err)
	assert.Equal(t, []call{{"", "2027-01-01", "2027-01-08"}}, fake.funnel)
	assert.Equal(t, usecase.SignupFunnel{SignedUp: 4, Verified: 3}, stats.Funnel)
}

// TestPlatformGaragesAtRisk turns the page into a limit and an offset.
func TestPlatformGaragesAtRisk(t *testing.T) {
	t.Parallel()

	fake := &fakeStats{}
	garages, total, err := usecase.NewPlatformStatsUseCase(fake, time.Now).GaragesAtRisk(t.Context(), 3, 20)
	require.NoError(t, err)
	assert.Equal(t, []int{20, 40}, fake.page)
	assert.Equal(t, 41, total)
	assert.Equal(t, "g1", garages[0].GarageID)
}
