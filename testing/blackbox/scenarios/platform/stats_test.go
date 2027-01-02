package platform_test

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	platformv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/platform/v1"

	"github.com/viettechno/vietgara-backend/testing/blackbox/fixture"
)

const (
	statsRead   = platformv1.PlatformPermission_PLATFORM_PERMISSION_STATS_READ
	statsDay    = platformv1.StatsPeriod_STATS_PERIOD_DAY
	statsWeek   = platformv1.StatsPeriod_STATS_PERIOD_WEEK
	statsMonth  = platformv1.StatsPeriod_STATS_PERIOD_MONTH
	realDomain  = "blackbox-real.vietgara.test"
	dateLayout  = "2006-01-02"
	vietnamZone = "Asia/Ho_Chi_Minh"
)

func statsQuery(period platformv1.StatsPeriod, from, to string) url.Values {
	q := url.Values{"from": {from}, "to": {to}}
	if period != platformv1.StatsPeriod_STATS_PERIOD_UNSPECIFIED {
		q.Set("period", period.String())
	}

	return q
}

// today is the figures of today in Vietnam (the period the dashboard's Today
// preset reads).
func today() url.Values {
	return statsQuery(statsDay, fixture.GarageDate(0), fixture.GarageDate(-1))
}

// figures is the three answers of the platform figures for one range.
type figures struct {
	signups  *platformv1.GetSignupStatsResponse
	licenses *platformv1.GetLicenseStatsResponse
	activity *platformv1.GetActivityStatsResponse
}

func readFigures(t *testing.T, actor *fixture.Actor, q url.Values) figures {
	t.Helper()

	ctx := t.Context()

	signups, err := actor.API.GetSignupStats(ctx, q)
	require.NoError(t, err)

	licenses, err := actor.API.GetLicenseStats(ctx, q)
	require.NoError(t, err)

	activity, err := actor.API.GetActivityStats(ctx, q)
	require.NoError(t, err)

	return figures{signups: signups, licenses: licenses, activity: activity}
}

func subscriptionsOf(f figures, plan, status string) int32 {
	for _, s := range f.licenses.GetSubscriptionsByPlan() {
		if s.GetPlanCode() == plan && s.GetStatus() == status {
			return s.GetCount()
		}
	}

	return 0
}

// Scenario: E2E-PLT-014: the platform figures count the day's sign-ups,
// licences and documents of real owners, and leave out the test users and the
// platform staff (FR-ADM-01..03, LLD PA6, PA9). Stubbed stack only: owners
// outside the test domain must read their verification e-mail. Other
// scenarios run at the same time, so the rises are minimums; the exact counts
// are in the integration tests of the functions.
func TestPlatformFiguresCountRealOwnersOnly(t *testing.T) {
	t.Parallel()

	admin := fixture.PlatformAdmin(t)
	before := readFigures(t, admin, today())

	a := fixture.NewBusinessOf(t, fixture.NewVerifiedOwnerAt(t, "plt014a", realDomain), "plt014a")
	fixture.StartTrial(t, fixture.NewVerifiedOwnerAt(t, "plt014b", realDomain))
	fixture.SwitchPlan(t, a.Owner, "starter")
	a.DraftQuote(t)
	a.Settlement(t)

	after := readFigures(t, admin, today())

	rise := func(name string, was, is, want int32) {
		t.Helper()
		assert.GreaterOrEqual(t, is-was, want, name)
	}

	s0, s1 := before.signups.GetTotals(), after.signups.GetTotals()
	rise("new users", s0.GetNewUsers(), s1.GetNewUsers(), 2)
	rise("verified users", s0.GetVerifiedUsers(), s1.GetVerifiedUsers(), 2)
	rise("new garages", s0.GetNewGarages(), s1.GetNewGarages(), 2)

	l0, l1 := before.licenses.GetTotals(), after.licenses.GetTotals()
	rise("new trials", l0.GetNewTrials(), l1.GetNewTrials(), 2)
	rise("conversions", l0.GetConversions(), l1.GetConversions(), 1)

	a0, a1 := before.activity.GetTotals(), after.activity.GetTotals()
	rise("quotes", a0.GetQuotes(), a1.GetQuotes(), 1)
	rise("repair orders", a0.GetRepairOrders(), a1.GetRepairOrders(), 1)
	rise("settlements", a0.GetSettlements(), a1.GetSettlements(), 1)
	rise("transactions", a0.GetTransactions(), a1.GetTransactions(), 3)
	rise("active garages", a0.GetActiveGarages(), a1.GetActiveGarages(), 1)
	assert.Equal(t, a1.GetQuotes()+a1.GetRepairOrders()+a1.GetSettlements(), a1.GetTransactions())

	rise("Starter active now", subscriptionsOf(before, "starter", "active"), subscriptionsOf(after, "starter", "active"), 1)

	// A test user and a member of platform staff, each with a garage, add
	// nothing. Other scenarios only register test users, so the real figures
	// do not move while these are made.
	tester := fixture.NewBusiness(t, "plt014t")
	tester.DraftQuote(t)

	staff := fixture.NewVerifiedOwnerAt(t, "plt014s", realDomain)
	newTeam(t, "PLT014", statsRead).join(t, admin, staff)
	fixture.StartTrial(t, staff)

	last := readFigures(t, admin, today())
	assert.Equal(t, s1.GetNewUsers(), last.signups.GetTotals().GetNewUsers(), "a test user and a member of staff are not new users")
	assert.Equal(t, s1.GetNewGarages(), last.signups.GetTotals().GetNewGarages(), "nor are their garages")
	assert.Equal(t, l1.GetNewTrials(), last.licenses.GetTotals().GetNewTrials(), "nor their trials")
	assert.Equal(t, a1.GetQuotes(), last.activity.GetTotals().GetQuotes(), "nor their quotes")
}

// Scenario: E2E-PLT-015: the platform figures are read with stats.read; the
// range rules, the empty buckets and the period before (FR-ADM-01..03, LLD
// PA2, PA4, PA5).
func TestPlatformFiguresNeedStatsRead(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	admin := fixture.PlatformAdmin(t)
	viewer := fixture.NewVerifiedOwner(t, "plt015")

	_, err := viewer.API.GetSignupStats(ctx, today())
	fixture.RequireAPIError(t, err, http.StatusForbidden, "PLATFORM_PERMISSION_REQUIRED")

	newTeam(t, "PLT015", statsRead).join(t, admin, viewer)

	got := readFigures(t, viewer, today())
	require.Len(t, got.signups.GetPoints(), 1)
	assert.Equal(t, fixture.GarageDate(0), got.signups.GetPoints()[0].GetPeriodLabel())

	// Seven days, one point a day with the zeros; the year by month.
	week, err := admin.API.GetSignupStats(ctx, statsQuery(statsDay, fixture.GarageDate(6), fixture.GarageDate(-1)))
	require.NoError(t, err)
	require.Len(t, week.GetPoints(), 7)

	for i, p := range week.GetPoints() {
		assert.Equal(t, fixture.GarageDate(6-i), p.GetPeriodLabel())
		require.NotNil(t, p.GetFigures(), "a day with nothing is a zero, not a gap")
	}

	zone, err := time.LoadLocation(vietnamZone)
	require.NoError(t, err)

	year := time.Now().In(zone).Year()
	from := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)

	months, err := admin.API.GetSignupStats(ctx, statsQuery(statsMonth, from.Format(dateLayout), from.AddDate(1, 0, 0).Format(dateLayout)))
	require.NoError(t, err)
	require.Len(t, months.GetPoints(), 12)
	assert.Equal(t, from.Format("2006-01"), months.GetPoints()[0].GetPeriodLabel())
	assert.Equal(t, from.AddDate(0, 11, 0).Format("2006-01"), months.GetPoints()[11].GetPeriodLabel())

	lastYear, err := admin.API.GetSignupStats(ctx,
		statsQuery(statsMonth, from.AddDate(-1, 0, 0).Format(dateLayout), from.Format(dateLayout)))
	require.NoError(t, err)
	assert.Equal(t, lastYear.GetTotals().GetNewUsers(), months.GetPreviousTotals().GetNewUsers(), "the period before is the year before")

	// The range rules.
	for name, q := range map[string]url.Values{
		"from after to": statsQuery(statsDay, fixture.GarageDate(0), fixture.GarageDate(1)),
		"367 days":      statsQuery(statsDay, fixture.GarageDate(366), fixture.GarageDate(-1)),
		"no period":     statsQuery(platformv1.StatsPeriod_STATS_PERIOD_UNSPECIFIED, fixture.GarageDate(0), fixture.GarageDate(-1)),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := admin.API.GetSignupStats(t.Context(), q)
			fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "VALIDATION_ERROR")
		})
	}

	unknown := today()
	unknown.Set("period", "STATS_PERIOD_HOUR")
	_, err = admin.API.GetSignupStats(ctx, unknown)
	fixture.RequireAPIError(t, err, http.StatusBadRequest, "")
}

// Scenario: E2E-PLT-017: the week bucket, the activation funnel, the active
// users and the garages at risk (FR-ADM-01, FR-ADM-04..06, LLD PA13 to PA16).
// Stubbed stack only, like E2E-PLT-014; the rises are minimums. Not parallel:
// it registers a real owner, and E2E-PLT-014 counts on the real figures
// standing still while it makes its test user and staff member.
func TestPlatformInsights(t *testing.T) {
	ctx := t.Context()
	admin := fixture.PlatformAdmin(t)
	thisWeek := statsQuery(statsWeek, fixture.GarageDate(0), fixture.GarageDate(-1))

	read := func() (*platformv1.GetSignupStatsResponse, *platformv1.GetActivityStatsResponse) {
		t.Helper()

		signups, err := admin.API.GetSignupStats(ctx, thisWeek)
		require.NoError(t, err)

		activity, err := admin.API.GetActivityStats(ctx, thisWeek)
		require.NoError(t, err)

		return signups, activity
	}

	s0, a0 := read()
	require.Len(t, s0.GetPoints(), 1)
	assert.Regexp(t, `^\d{4}-W\d{2}$`, s0.GetPoints()[0].GetPeriodLabel())

	b := fixture.NewBusinessOf(t, fixture.NewVerifiedOwnerAt(t, "plt017", realDomain), "plt017")
	b.DraftQuote(t)

	s1, a1 := read()

	rise := func(name string, was, is int32) {
		t.Helper()
		assert.GreaterOrEqual(t, is-was, int32(1), name)
	}

	f0, f1 := s0.GetFunnel(), s1.GetFunnel()
	rise("signed up", f0.GetSignedUp(), f1.GetSignedUp())
	rise("verified", f0.GetVerified(), f1.GetVerified())
	rise("with a garage", f0.GetWithGarage(), f1.GetWithGarage())
	rise("with a transaction", f0.GetWithTransaction(), f1.GetWithTransaction())
	rise("activated garages", s0.GetTotals().GetActivatedGarages(), s1.GetTotals().GetActivatedGarages())
	rise("active users", a0.GetTotals().GetActiveUsers(), a1.GetTotals().GetActiveUsers())
	rise("active users now", a0.GetActiveUsersNow(), a1.GetActiveUsersNow())
	assert.LessOrEqual(t, f1.GetConverted(), f1.GetWithTransaction(), "the funnel never widens")

	// The list is for garage_directory.read; the new garage has a transaction.
	list, err := admin.API.ListGaragesAtRisk(ctx, url.Values{"pageSize": {"100"}})
	require.NoError(t, err)
	require.NotNil(t, list.GetPagination())

	for _, g := range list.GetData() {
		assert.NotEqual(t, b.GarageID, g.GetGarageId())
	}

	viewer := fixture.NewVerifiedOwner(t, "plt017v")
	newTeam(t, "PLT017", statsRead).join(t, admin, viewer)

	_, err = viewer.API.ListGaragesAtRisk(ctx, url.Values{})
	fixture.RequireAPIError(t, err, http.StatusForbidden, "PLATFORM_PERMISSION_REQUIRED")
}
