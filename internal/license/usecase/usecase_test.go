package usecase_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/license/domain"
	"github.com/viettechno/vietgara-backend/internal/license/licensetest"
	"github.com/viettechno/vietgara-backend/internal/license/usecase"
	"github.com/viettechno/vietgara-backend/internal/middleware"
	"github.com/viettechno/vietgara-backend/internal/platform/access"
	"github.com/viettechno/vietgara-backend/internal/platform/feature"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

var errBoom = errors.New("boom")

// trialLength is the length of the trial in the fake catalogue (60 days).
const trialLength = 60 * 24 * time.Hour

func requireReason(t *testing.T, err error, reason string) {
	t.Helper()
	require.Error(t, err)
	require.Equal(t, reason, apperror.ReasonOf(err), err)
}

//go:fix inline

func TestTrialStartsWithTheFirstGarage(t *testing.T) {
	t.Parallel()

	e := licensetest.NewEnv()
	ctx := t.Context()

	// Reading starts nothing: an owner without a garage has no subscription.
	_, _, err := e.Subscriptions.GetMine(ctx, "user-1")
	requireReason(t, err, domain.ReasonNoSubscription)
	assert.NotContains(t, e.Store.Events, usecase.EventEntitlementUpdated)

	// The first garage's limit check starts the trial.
	require.NoError(t, e.Entitlements.CheckLimit(ctx, "user-1", domain.LimitGarages, 0))

	// The entitlements are not cached while the garage's transaction is open:
	// were it rolled back, the cache would hold a trial that does not exist.
	cached, err := e.Cache.Get(ctx, "user-1")
	require.NoError(t, err)
	assert.Nil(t, cached)

	sub, usage, err := e.Subscriptions.GetMine(ctx, "user-1")
	require.NoError(t, err)
	assert.Equal(t, domain.StatusTrial, sub.Status)
	assert.Equal(t, e.Now.Add(trialLength), sub.CurrentPeriodEnd)
	assert.Equal(t, usecase.Usage{}, usage)
	assert.Contains(t, e.Store.Events, usecase.EventEntitlementUpdated)

	// A second garage keeps the subscription (the trial is not restarted),
	// and the plan limit applies.
	e.Now = e.Now.Add(24 * time.Hour)
	requireReason(t, e.Entitlements.CheckLimit(ctx, "user-1", domain.LimitGarages, 1), domain.ReasonPlanLimitReached)

	again, _, err := e.Subscriptions.GetMine(ctx, "user-1")
	require.NoError(t, err)
	assert.Equal(t, sub.ID, again.ID)
	assert.Equal(t, sub.CurrentPeriodEnd, again.CurrentPeriodEnd)

	plans, err := e.Subscriptions.ListPlans(ctx)
	require.NoError(t, err)
	require.Len(t, plans, 2)
	assert.Equal(t, "starter", plans[0].Code)
}

// A cache entry that outlived the subscription (migration 114 deletes trials
// that were never used) does not stop the first garage from starting the trial.
func TestFirstGarageStartsTheTrialDespiteAStaleCacheEntry(t *testing.T) {
	t.Parallel()

	e := licensetest.NewEnv()
	ctx := t.Context()

	require.NoError(t, e.Cache.Set(ctx, &domain.Entitlements{UserID: "ghost", Status: domain.StatusTrial, PlanCode: "trial", MaxGarages: 1}))

	require.NoError(t, e.Entitlements.CheckLimit(ctx, "ghost", domain.LimitGarages, 0))

	sub, _, err := e.Subscriptions.GetMine(ctx, "ghost")
	require.NoError(t, err)
	assert.Equal(t, domain.StatusTrial, sub.Status)
}

// The no-plan message needs the trial length, which is not in the plan list.
func TestTrialDays(t *testing.T) {
	t.Parallel()

	e := licensetest.NewEnv()
	ctx := t.Context()

	days, err := e.Subscriptions.TrialDays(ctx)
	require.NoError(t, err)
	assert.Equal(t, 60, days)

	e.Store.Fail["plans.code"] = domain.ErrPlanNotFound
	days, err = e.Subscriptions.TrialDays(ctx)
	require.NoError(t, err, "no trial plan is not an error")
	assert.Zero(t, days)

	e.Store.Fail["plans.code"] = errBoom
	_, err = e.Subscriptions.TrialDays(ctx)
	require.Error(t, err)
}

func TestNoTrialWithoutAGarage(t *testing.T) {
	t.Parallel()

	e := licensetest.NewEnv()
	ctx := t.Context()

	// Staff and documents need a garage, which needs a subscription.
	requireReason(t, e.Entitlements.CheckLimit(ctx, "user-1", domain.LimitStaff, 0), domain.ReasonNoSubscription)
	requireReason(t, consume(ctx, e, "user-1", "quote"), domain.ReasonNoSubscription)

	_, err := e.Payments.Start(ctx, "user-1", "p-pro", domain.PaymentChange)
	requireReason(t, err, domain.ReasonNoSubscription)

	_, _, err = e.Subscriptions.GetMine(ctx, "user-1")
	requireReason(t, err, domain.ReasonNoSubscription)
}

func TestGaragePlan(t *testing.T) {
	t.Parallel()

	e := licensetest.NewEnv()
	ctx := t.Context()
	e.Store.Owners["g-1"] = "owner"

	_, _, err := e.Entitlements.GaragePlan(ctx, "g-1")
	requireReason(t, err, domain.ReasonNoSubscription)

	_, _, err = e.Entitlements.GaragePlan(ctx, "unknown-garage")
	requireReason(t, err, apperror.ReasonNotFound)

	require.NoError(t, e.StartTrial(ctx, "owner"))
	e.Store.Garages["owner"], e.Store.Staff["owner"] = 1, 2

	sub, usage, err := e.Entitlements.GaragePlan(ctx, "g-1")
	require.NoError(t, err)
	assert.Equal(t, domain.StatusTrial, sub.Status)
	assert.Equal(t, "trial", sub.Plan.Code)
	assert.Equal(t, usecase.Usage{Garages: 1, Staff: 2}, usage)
}

// The day boundary of the daily limit (E2E-QUO-012, E2E-BIL-010). A day is a
// day in Vietnam (UTC+7), not in UTC: the count restarts at 17:00 UTC and keeps
// going across midnight UTC.
func TestDailyLimitFollowsTheVietnameseDay(t *testing.T) {
	t.Parallel()

	e := licensetest.NewEnv()
	ctx := t.Context()
	require.NoError(t, e.StartTrial(ctx, "owner"))

	consume := func(at time.Time) error {
		e.Now = at

		return consume(ctx, e, "owner", "quote")
	}

	// The trial allows two a day. 23:59:59 on 1 Nov in Vietnam is still that day.
	lastSecond := time.Date(2026, 11, 1, 16, 59, 59, 0, time.UTC)
	require.NoError(t, consume(lastSecond))
	require.NoError(t, consume(lastSecond))
	requireReason(t, consume(lastSecond), domain.ReasonPlanLimitReached)

	// One second later it is 2 Nov in Vietnam: a new day, a new count.
	midnight := lastSecond.Add(time.Second)
	require.NoError(t, consume(midnight))

	// Midnight UTC is 07:00 on 2 Nov in Vietnam: the same day as the line above, so the count goes on.
	require.NoError(t, consume(time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)))
	requireReason(t, consume(time.Date(2026, 11, 2, 0, 0, 1, 0, time.UTC)), domain.ReasonPlanLimitReached)

	// The next Vietnamese midnight is 17:00 UTC on 2 Nov.
	require.NoError(t, consume(time.Date(2026, 11, 2, 17, 0, 0, 0, time.UTC)))
}

func TestSubscriptionFailures(t *testing.T) {
	t.Parallel()

	ctx := t.Context()

	for op, call := range map[string]func(e *licensetest.Env) error{
		"plans.code":  func(e *licensetest.Env) error { return e.StartTrial(ctx, "a") },
		"subs.create": func(e *licensetest.Env) error { return e.StartTrial(ctx, "a") },
		"plans.list": func(e *licensetest.Env) error {
			_, err := e.Subscriptions.ListPlans(ctx)
			return err
		},
		"subs.find": func(e *licensetest.Env) error {
			_, _, err := e.Subscriptions.GetMine(ctx, "a")
			return err
		},
		"usage": func(e *licensetest.Env) error {
			_, _, err := e.Subscriptions.GetMine(ctx, "a")
			return err
		},
	} {
		e := licensetest.NewEnv()
		if op != "plans.code" && op != "subs.create" && op != "subs.find" {
			require.NoError(t, e.StartTrial(ctx, "a"))
		}

		e.Store.Fail[op] = errBoom
		require.Error(t, call(e), op)
	}
}

func TestEntitlements(t *testing.T) {
	t.Parallel()

	e := licensetest.NewEnv()
	ctx := t.Context()
	e.Store.Owners["g-1"] = "owner"

	_, err := e.Entitlements.Get(ctx, "owner")
	requireReason(t, err, domain.ReasonNoSubscription)

	require.NoError(t, e.StartTrial(ctx, "owner"))

	got, err := e.Entitlements.Get(ctx, "owner")
	require.NoError(t, err)
	assert.Equal(t, domain.StatusTrial, got.Status)

	cached, err := e.Entitlements.Get(ctx, "owner")
	require.NoError(t, err)
	assert.Equal(t, got, cached)

	enabled, err := e.Entitlements.HasFeature(ctx, "g-1", feature.Reports)
	require.NoError(t, err)
	assert.True(t, enabled)

	require.NoError(t, e.Entitlements.CheckLimit(ctx, "owner", domain.LimitGarages, 0))
	requireReason(t, e.Entitlements.CheckLimit(ctx, "owner", domain.LimitGarages, 1), domain.ReasonPlanLimitReached)
	requireReason(t, e.Entitlements.CheckLimit(ctx, "owner", "max_bays", 0), apperror.ReasonInternal)
	require.NoError(t, e.Entitlements.CheckLimit(ctx, "other", domain.LimitGarages, 0), "starts the trial")

	require.NoError(t, consume(ctx, e, "owner", "quote"))
	require.NoError(t, consume(ctx, e, "owner", "quote"))
	requireReason(t, consume(ctx, e, "owner", "quote"), domain.ReasonPlanLimitReached)

	_, usage, err := e.Subscriptions.GetMine(ctx, "owner")
	require.NoError(t, err)
	assert.Equal(t, 2, usage.TransactionsToday, "a refused document is not counted")

	require.NoError(t, e.Entitlements.Invalidate(ctx, "owner"))

	_, err = e.Entitlements.Get(ctx, "nobody")
	requireReason(t, err, domain.ReasonNoSubscription)
	_, _, err = e.Entitlements.GaragePlan(ctx, "unknown-garage")
	requireReason(t, err, apperror.ReasonNotFound)
	_, err = e.Entitlements.HasFeature(ctx, "unknown-garage", feature.Reports)
	requireReason(t, err, apperror.ReasonNotFound)

	e.Store.Fail["plans.code"] = errBoom
	require.Error(t, e.Entitlements.CheckLimit(ctx, "brand-new", domain.LimitStaff, 0))
	require.Error(t, consume(ctx, e, "brand-new", "quote"))
}

func TestLicense(t *testing.T) {
	t.Parallel()

	e := licensetest.NewEnv()
	ctx := t.Context()
	e.Store.Owners["g-1"] = "owner"

	l, err := e.Entitlements.License(ctx, "g-1")
	require.NoError(t, err)
	assert.Equal(t, middleware.License{Mode: middleware.LicenseFull}, l, "no subscription yet")

	has, err := e.Entitlements.HasFeature(ctx, "g-1", feature.Reports)
	require.NoError(t, err)
	assert.True(t, has, "no subscription yet: nothing is excluded")

	require.NoError(t, e.StartTrial(ctx, "owner"))

	// The authorized access in the context names the owner.
	actx := access.WithAccess(ctx, &access.Access{GarageID: "g-2", OwnerUserID: "owner"})
	l, err = e.Entitlements.License(actx, "g-2")
	require.NoError(t, err)
	assert.Equal(t, middleware.LicenseFull, l.Mode)
	assert.Empty(t, l.Excluded, "the trial includes every feature")

	e.Now = e.Now.Add(trialLength + time.Hour)
	require.NoError(t, e.Expiry.Run(ctx))
	l, err = e.Entitlements.License(ctx, "g-1")
	require.NoError(t, err)
	assert.Equal(t, middleware.LicenseReadOnly, l.Mode)

	e.Now = e.Now.Add(domain.GracePeriod)
	require.NoError(t, e.Expiry.Run(ctx))
	l, err = e.Entitlements.License(ctx, "g-1")
	require.NoError(t, err)
	assert.Equal(t, middleware.LicenseLocked, l.Mode)

	_, err = e.Entitlements.License(ctx, "unknown")
	require.Error(t, err)

	e.Store.Fail["subs.find"] = errBoom
	require.NoError(t, e.Entitlements.Invalidate(ctx, "owner"))
	_, err = e.Entitlements.License(ctx, "g-1")
	require.Error(t, err)
}

// The plan's exclusions are what the interceptor and the jobs see: on a plan
// that leaves reports out, reports is excluded and the rest is included, and a
// locked or read-only subscription still reports the same exclusions.
func TestLicenseCarriesTheExcludedFeatures(t *testing.T) {
	t.Parallel()

	e := trialOwner(t)
	ctx := t.Context()
	e.Store.Owners["g-1"] = "user-1"

	// The starter plan of the test catalogue excludes reports.
	payNow(t, e, "p-starter", domain.PaymentChange)

	l, err := e.Entitlements.License(ctx, "g-1")
	require.NoError(t, err)
	assert.Equal(t, middleware.LicenseFull, l.Mode)
	assert.Equal(t, []feature.Feature{feature.Reports}, l.Excluded)
	assert.True(t, l.Excludes(feature.Reports))
	assert.False(t, l.Excludes(feature.Inventory))
	assert.False(t, l.Excludes(feature.Core), "core is never excluded")

	for f, want := range map[feature.Feature]bool{feature.Reports: false, feature.Inventory: true, feature.Receivables: true} {
		got, err := e.Entitlements.HasFeature(ctx, "g-1", f)
		require.NoError(t, err)
		assert.Equal(t, want, got, f)
	}

	// The cache holds the exclusions, not the included list: a feature added to
	// the catalogue is included at once.
	cached, err := e.Cache.Get(ctx, "user-1")
	require.NoError(t, err)
	require.NotNil(t, cached)
	assert.Equal(t, []feature.Feature{feature.Reports}, cached.ExcludedFeatures)
	assert.Equal(t, []feature.Feature{feature.Inventory, feature.Receivables, feature.Booking}, cached.Features())

	// A lapsed subscription is locked, and the exclusions stay.
	e.Now = e.Now.AddDate(1, 0, 1).Add(domain.GracePeriod)
	require.NoError(t, e.Expiry.Run(ctx))
	require.NoError(t, e.Expiry.Run(ctx))

	l, err = e.Entitlements.License(ctx, "g-1")
	require.NoError(t, err)
	assert.Equal(t, middleware.LicenseLocked, l.Mode)
	assert.Equal(t, []feature.Feature{feature.Reports}, l.Excluded)
}

func TestExpiryJobAnnouncesALapse(t *testing.T) {
	t.Parallel()

	ctx := t.Context()

	lapsed := func() *licensetest.Env {
		e := licensetest.NewEnv()
		require.NoError(t, e.StartTrial(ctx, "a"))
		e.Now = e.Now.Add(trialLength + time.Hour)

		return e
	}

	e := lapsed()
	require.NoError(t, e.Expiry.Run(ctx))
	assert.Contains(t, e.Store.Events, usecase.EventSubscriptionStatusChanged)

	// The e-mail of a lapse carries what to pay and where, so reading the
	// payment details is part of the transition.
	e = lapsed()
	e.Store.Fail["payments.settings"] = errBoom
	require.Error(t, e.Expiry.Run(ctx))
}

func TestExpiryJob(t *testing.T) {
	t.Parallel()

	e := licensetest.NewEnv()
	ctx := t.Context()
	require.NoError(t, e.StartTrial(ctx, "a"))

	e.Now = e.Now.Add(trialLength - 6*24*time.Hour)
	require.NoError(t, e.Expiry.Run(ctx))
	assert.Contains(t, e.Store.Events, usecase.EventSubscriptionExpiringSoon)

	events := len(e.Store.Events)
	require.NoError(t, e.Expiry.Run(ctx))
	assert.Len(t, e.Store.Events, events, "reminded once")

	e.Store.Fail["subs.due"] = errBoom
	require.Error(t, e.Expiry.Run(ctx))

	delete(e.Store.Fail, "subs.due")
	e.Now = e.Now.Add(7 * 24 * time.Hour)
	e.Store.Fail["subs.update"] = errBoom
	require.Error(t, e.Expiry.Run(ctx))

	delete(e.Store.Fail, "subs.update")
	e.Store.Fail["events"] = errBoom
	require.Error(t, e.Expiry.Run(ctx))

	delete(e.Store.Fail, "events")
	e.Store.Fail["subs.lock"] = errBoom
	require.Error(t, e.Expiry.Run(ctx))

	loop, cancel := context.WithCancel(ctx)
	done := make(chan struct{})

	go func() {
		e.Expiry.Schedule(loop, time.Hour)
		close(done)
	}()

	cancel()
	<-done
}

func TestAdmin(t *testing.T) {
	t.Parallel()

	e := licensetest.NewEnv()
	ctx := t.Context()

	plan, err := e.Subscriptions.CreatePlan(ctx, usecase.PlanFields{
		Code: new("chain"), Name: new(" Chain "), Price: new(int64(1490000)), Currency: new(" vnd "),
		BillingCycle: new(domain.BillingCycleMonthly), MaxGarages: new(10), MaxStaff: new(100), MaxTransactionsPerDay: new(1000),
		ExcludedFeatures: &[]domain.Feature{domain.FeatureReports, domain.FeatureInventory}, Public: new(true), Active: new(true), SortOrder: new(30),
		Description: new("desc"),
	})
	require.NoError(t, err)
	assert.Equal(t, "Chain", plan.Name)
	assert.Equal(t, "VND", plan.Currency)
	assert.Equal(t, []domain.Feature{domain.FeatureInventory, domain.FeatureReports}, plan.ExcludedFeatures)

	_, err = e.Subscriptions.CreatePlan(ctx, usecase.PlanFields{Code: new("chain"), Name: new("X"), MaxGarages: new(1), MaxTransactionsPerDay: new(1)})
	requireReason(t, err, domain.ReasonPlanCodeTaken)
	_, err = e.Subscriptions.CreatePlan(ctx, usecase.PlanFields{Code: new("Bad Code")})
	requireReason(t, err, apperror.ReasonValidation)

	updated, err := e.Subscriptions.UpdatePlan(ctx, plan.ID, usecase.PlanFields{Code: new("renamed"), Name: new("Chain+"), Active: new(false)})
	require.NoError(t, err)
	assert.Equal(t, "chain", updated.Code, "code is immutable")
	assert.False(t, updated.Active)

	_, err = e.Subscriptions.UpdatePlan(ctx, plan.ID, usecase.PlanFields{MaxGarages: new(0)})
	requireReason(t, err, apperror.ReasonValidation)
	_, err = e.Subscriptions.UpdatePlan(ctx, "missing", usecase.PlanFields{})
	requireReason(t, err, apperror.ReasonNotFound)

	all, err := e.Subscriptions.ListAllPlans(ctx)
	require.NoError(t, err)
	assert.Len(t, all, 5)

	require.NoError(t, e.StartTrial(ctx, "user-1"))
	e.Store.Emails["user-1"] = "owner@example.com"

	page, err := e.Subscriptions.ListSubscriptions(ctx, usecase.SubscriptionFilter{Query: "owner", Page: 1, PageSize: 20})
	require.NoError(t, err)
	require.Equal(t, 1, page.Total)

	extended, err := e.Subscriptions.ExtendSubscription(ctx, page.Items[0].Subscription.ID, 30)
	require.NoError(t, err)
	assert.Equal(t, e.Now.Add(trialLength+30*24*time.Hour), extended.CurrentPeriodEnd)
	assert.Contains(t, e.Store.Audits, "subscription.extended")

	_, err = e.Subscriptions.ExtendSubscription(ctx, extended.ID, 0)
	requireReason(t, err, apperror.ReasonValidation)
	_, err = e.Subscriptions.ExtendSubscription(ctx, "missing", 1)
	requireReason(t, err, domain.ReasonNoSubscription)

	e.Store.Fail["plans.list"] = errBoom
	_, err = e.Subscriptions.ListAllPlans(ctx)
	require.Error(t, err)

	e.Store.Fail["subs.search"] = errBoom
	_, err = e.Subscriptions.ListSubscriptions(ctx, usecase.SubscriptionFilter{})
	require.Error(t, err)

	e.Store.Fail["plans.update"] = errBoom
	_, err = e.Subscriptions.UpdatePlan(ctx, plan.ID, usecase.PlanFields{})
	require.Error(t, err)

	e.Store.AuditErr = errBoom
	_, err = e.Subscriptions.CreatePlan(ctx, usecase.PlanFields{Code: new("x1"), Name: new("X"), MaxGarages: new(1), MaxTransactionsPerDay: new(1)})
	requireReason(t, err, apperror.ReasonInternal)
}
