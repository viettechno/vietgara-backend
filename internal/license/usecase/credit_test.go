package usecase_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/license/domain"
	"github.com/viettechno/vietgara-backend/internal/license/licensetest"
	"github.com/viettechno/vietgara-backend/internal/license/usecase"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

// payNow starts, declares and approves a payment, as the owner and an admin do.
func payNow(t *testing.T, e *licensetest.Env, planID string, kind domain.PaymentKind) *domain.Subscription {
	t.Helper()

	ctx := t.Context()

	v, err := e.Payments.Start(ctx, "user-1", planID, kind)
	require.NoError(t, err)

	_, err = e.Payments.Submit(ctx, "user-1", v.Request.ID, declare(v.Request.AmountDue))
	require.NoError(t, err)

	sub, err := e.Payments.Approve(ctx, "admin", v.Request.ID, "ok")
	require.NoError(t, err)

	return sub
}

// Credit lapses one year after it was earned and payments use the oldest first.
func TestCreditIsUsedOldestFirstAndLapsesAfterAYear(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	e := trialOwner(t)
	sub := payNow(t, e, "p-pro", domain.PaymentChange)
	first := e.Now

	_, err := e.Payments.AdjustCredit(ctx, "admin", sub.ID, 500000, "lot A")
	require.NoError(t, err)

	e.Now = e.Now.AddDate(0, 6, 0)

	_, err = e.Payments.AdjustCredit(ctx, "admin", sub.ID, 300000, "lot B")
	require.NoError(t, err)

	got, _, err := e.Subscriptions.GetMine(ctx, "user-1")
	require.NoError(t, err)
	assert.Equal(t, int64(800000), got.CreditBalance)
	require.NotNil(t, got.NextCreditExpiry)
	assert.Equal(t, first.AddDate(1, 0, 0), *got.NextCreditExpiry, "the next lot to lapse is the oldest")

	// A renewal of the 599,000 plan takes all of A and 99,000 of B.
	renewed := payNow(t, e, "p-pro", domain.PaymentRenew)
	assert.Equal(t, int64(201000), renewed.CreditBalance)

	got, _, err = e.Subscriptions.GetMine(ctx, "user-1")
	require.NoError(t, err)
	assert.Equal(t, e.Now.AddDate(1, 0, 0), *got.NextCreditExpiry, "lot A is used up, so lot B is next")

	// Past B's year the rest lapses when the job runs.
	e.Now = e.Now.AddDate(1, 0, 0)
	require.NoError(t, e.Expiry.Run(ctx))

	got, _, err = e.Subscriptions.GetMine(ctx, "user-1")
	require.NoError(t, err)
	assert.Zero(t, got.CreditBalance)
	assert.Nil(t, got.NextCreditExpiry)

	ledger := e.Store.Ledger()
	last := ledger[len(ledger)-1]
	assert.Equal(t, domain.CreditExpired, last.Kind)
	assert.Equal(t, int64(-201000), last.Amount)
	assert.Contains(t, e.Store.Events, usecase.EventCreditChanged)

	require.NoError(t, e.Expiry.Run(ctx), "nothing is left to lapse")
	assert.Len(t, e.Store.Ledger(), len(ledger))
}

// A quote counts only credit that has not lapsed, and an approval refuses the
// credit of a quote that lapsed since (FR-LIC-08, FR-LIC-09).
func TestLapsedCreditIsNeverApplied(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	e := trialOwner(t)
	sub := payNow(t, e, "p-pro", domain.PaymentChange)

	_, err := e.Payments.AdjustCredit(ctx, "admin", sub.ID, 500000, "goodwill")
	require.NoError(t, err)

	quoted, err := e.Payments.Start(ctx, "user-1", "p-pro", domain.PaymentRenew)
	require.NoError(t, err)
	assert.Equal(t, int64(500000), quoted.Request.CreditApplied)

	_, err = e.Payments.Submit(ctx, "user-1", quoted.Request.ID, declare(quoted.Request.AmountDue))
	require.NoError(t, err)

	// The credit lapses before the admin looks at the request.
	e.Now = e.Now.AddDate(1, 1, 0)

	_, err = e.Payments.Approve(ctx, "admin", quoted.Request.ID, "late")
	requireReason(t, err, domain.ReasonCreditExpired)

	got, err := e.Payments.GetMine(ctx, "user-1", quoted.Request.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.PaymentSubmitted, got.Request.Status, "the request stays waiting")

	// The owner is quoted again, now without the lapsed credit.
	_, err = e.Payments.Cancel(ctx, "user-1", quoted.Request.ID)
	require.NoError(t, err)

	again, err := e.Payments.Start(ctx, "user-1", "p-pro", domain.PaymentRenew)
	require.NoError(t, err)
	assert.Zero(t, again.Request.CreditApplied)
	assert.Equal(t, again.Request.QuotedAmount, again.Request.AmountDue)
}

func TestCashPayment(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	e := trialOwner(t)

	cash := func(planID string) usecase.RequestView {
		v, err := e.Payments.Start(ctx, "user-1", planID, domain.PaymentChange)
		require.NoError(t, err)
		require.Positive(t, v.Request.AmountDue)

		return v
	}

	v := cash("p-pro")

	// A bank transfer still needs its evidence.
	_, err := e.Payments.Submit(ctx, "user-1", v.Request.ID, usecase.Declaration{PayerName: "A", TransferredAmount: v.Request.AmountDue})
	requireReason(t, err, domain.ReasonEvidenceRequired)

	_, err = e.Payments.Submit(ctx, "user-1", v.Request.ID, usecase.Declaration{
		Method: "card", PayerName: "A", TransferredAmount: v.Request.AmountDue,
	})
	require.Error(t, err, "an unknown method")

	_, err = e.Payments.Submit(ctx, "user-1", v.Request.ID, usecase.Declaration{
		Method: domain.PaymentCash, PayerName: "Nguyen Van A", TransferredAmount: v.Request.AmountDue,
	})
	require.Error(t, err, "cash needs the date it was handed over")

	_, err = e.Payments.Submit(ctx, "user-1", v.Request.ID, usecase.Declaration{
		Method: domain.PaymentBankTransfer, PayerName: "Nguyen Van A", TransferredAmount: v.Request.AmountDue,
		CashNote: "not a cash payment",
	})
	require.ErrorIs(t, err, domain.ErrInvalidDeclaration, "cash notes are only valid for cash payments")

	paid := e.Now
	_, err = e.Payments.Submit(ctx, "user-1", v.Request.ID, usecase.Declaration{
		Method: domain.PaymentCash, PayerName: "Nguyen Van A", TransferredAmount: v.Request.AmountDue,
		PaidAt: &paid, CashNote: strings.Repeat("💵", 2001),
	})
	require.ErrorIs(t, err, domain.ErrInvalidDeclaration, "cash notes are limited by Unicode code points")

	submitted, err := e.Payments.Submit(ctx, "user-1", v.Request.ID, usecase.Declaration{
		Method: domain.PaymentCash, PayerName: "Nguyen Van A", PayerBank: "ignored", TransferredAmount: v.Request.AmountDue,
		PaidAt: &paid, CashNote: "  Received at the front desk  ",
	})
	require.NoError(t, err)
	assert.Equal(t, domain.PaymentCash, submitted.Request.PaymentMethod)
	assert.Equal(t, "Received at the front desk", submitted.Request.CashNote)
	assert.Empty(t, submitted.Request.PayerBank, "a cash payment has no bank details")
	assert.Empty(t, submitted.Request.EvidenceFileID)
	assert.False(t, submitted.Request.AmountMismatch)

	sub, err := e.Payments.Approve(ctx, "admin", v.Request.ID, "received in cash")
	require.NoError(t, err)
	assert.Equal(t, "p-pro", sub.PlanID)
	assert.Equal(t, domain.StatusActive, sub.Status)
}

// Only the kinds a plan counts use its daily limit (FR-LIC-02).
func TestOnlyCountedKindsUseTheDailyLimit(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	e := licensetest.NewEnv()

	trial, err := e.Store.Plans().FindByCode(ctx, domain.TrialPlanCode)
	require.NoError(t, err)

	trial.MaxTransactionsPerDay = 1
	trial.CountedKinds = []domain.TransactionKind{domain.TransactionRepairOrder}
	require.NoError(t, e.Store.Plans().Update(ctx, trial))
	require.NoError(t, e.StartTrial(ctx, "owner"))

	for range 3 {
		require.NoError(t, consume(ctx, e, "owner", "quote"), "quotes are not counted")
		require.NoError(t, consume(ctx, e, "owner", "settlement"), "nor are settlements")
	}

	require.NoError(t, consume(ctx, e, "owner", "repair_order"))
	requireReason(t, consume(ctx, e, "owner", "repair_order"), domain.ReasonPlanLimitReached)

	usage, err := e.Subscriptions.Usage(ctx, "owner")
	require.NoError(t, err)
	assert.Equal(t, 1, usage.TransactionsToday, "a refused document is not counted")

	// The admin makes quotes count too.
	trial.CountedKinds = []domain.TransactionKind{domain.TransactionRepairOrder, domain.TransactionQuote}
	require.NoError(t, e.Store.Plans().Update(ctx, trial))
	require.NoError(t, e.Entitlements.Invalidate(ctx, "owner"))

	requireReason(t, consume(ctx, e, "owner", "quote"), domain.ReasonPlanLimitReached)
}

// consume counts one document and drops the release function: for the tests
// whose documents are all created.
func consume(ctx context.Context, e *licensetest.Env, owner, kind string) error {
	_, err := e.Entitlements.ConsumeTransaction(ctx, owner, kind)

	return err
}

// A document that is not created after all gives its count back, from the day
// it was counted on, so a failure does not use up the owner's day; a kind the
// plan does not count has nothing to give back.
func TestReleaseGivesTheDayBack(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	e := licensetest.NewEnv()

	trial, err := e.Store.Plans().FindByCode(ctx, domain.TrialPlanCode)
	require.NoError(t, err)

	trial.MaxTransactionsPerDay = 2
	trial.CountedKinds = []domain.TransactionKind{domain.TransactionRepairOrder}
	require.NoError(t, e.Store.Plans().Update(ctx, trial))
	require.NoError(t, e.StartTrial(ctx, "owner"))
	require.NoError(t, e.StartTrial(ctx, "other"))

	today := func() int {
		usage, err := e.Subscriptions.Usage(ctx, "owner")
		require.NoError(t, err)

		return usage.TransactionsToday
	}

	first, err := e.Entitlements.ConsumeTransaction(ctx, "owner", "repair_order")
	require.NoError(t, err)
	require.NoError(t, consume(ctx, e, "owner", "repair_order"))

	refused, err := e.Entitlements.ConsumeTransaction(ctx, "owner", "repair_order")
	requireReason(t, err, domain.ReasonPlanLimitReached)
	assert.Nil(t, refused, "a refused document has nothing to give back")
	assert.Equal(t, 2, today())

	notCounted, err := e.Entitlements.ConsumeTransaction(ctx, "owner", "quote")
	require.NoError(t, err)
	require.NotNil(t, notCounted, "release is never nil")
	notCounted(ctx)
	assert.Equal(t, 2, today(), "a quote is not counted, so nothing is given back")

	first(ctx)
	assert.Equal(t, 1, today())
	require.NoError(t, consume(ctx, e, "owner", "repair_order"), "the freed slot can be used")

	first(ctx)
	assert.Equal(t, 2, today(), "a release called twice gives back once")

	// The plan stops counting repair orders after a document was counted: the
	// release still gives that count back, because it does not ask the plan again.
	last, err := e.Entitlements.ConsumeTransaction(ctx, "other", "repair_order")
	require.NoError(t, err)

	usage, err := e.Subscriptions.Usage(ctx, "other")
	require.NoError(t, err)
	assert.Equal(t, 1, usage.TransactionsToday)

	trial.CountedKinds = []domain.TransactionKind{domain.TransactionQuote}
	require.NoError(t, e.Store.Plans().Update(ctx, trial))
	require.NoError(t, e.Entitlements.Invalidate(ctx, "other"))

	last(ctx)

	usage, err = e.Subscriptions.Usage(ctx, "other")
	require.NoError(t, err)
	assert.Zero(t, usage.TransactionsToday)
}

// A release made after midnight in Vietnam gives back to the day that was counted.
func TestReleaseKeepsTheDayItWasCountedOn(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	e := licensetest.NewEnv()

	trial, err := e.Store.Plans().FindByCode(ctx, domain.TrialPlanCode)
	require.NoError(t, err)

	trial.MaxTransactionsPerDay = 5
	trial.CountedKinds = []domain.TransactionKind{domain.TransactionRepairOrder}
	require.NoError(t, e.Store.Plans().Update(ctx, trial))
	require.NoError(t, e.StartTrial(ctx, "owner"))

	e.Now = time.Date(2026, 11, 1, 16, 59, 59, 0, time.UTC) // 23:59:59 on 1 Nov in Vietnam
	release, err := e.Entitlements.ConsumeTransaction(ctx, "owner", "repair_order")
	require.NoError(t, err)

	e.Now = e.Now.Add(2 * time.Second) // 00:00:01 on 2 Nov
	require.NoError(t, consume(ctx, e, "owner", "repair_order"))

	release(ctx)

	usage, err := e.Subscriptions.Usage(ctx, "owner")
	require.NoError(t, err)
	assert.Equal(t, 1, usage.TransactionsToday, "today's count is not touched")

	e.Now = e.Now.Add(-2 * time.Second)

	usage, err = e.Subscriptions.Usage(ctx, "owner")
	require.NoError(t, err)
	assert.Zero(t, usage.TransactionsToday, "yesterday's count was given back")
}

// While subscriptions use a plan its commercial terms are locked: a change
// means a new plan. The name, visibility and availability stay editable, the
// terms of a plan nobody uses stay editable, and so do those of the trial plan.
func TestSubscribedPlanTermsAreLocked(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	e := trialOwner(t)

	plan, err := e.Subscriptions.CreatePlan(ctx, usecase.PlanFields{
		Code: new("enterprise"), Name: new("Enterprise"), Price: new(int64(900000)), MaxGarages: new(20), MaxStaff: new(200),
		MaxTransactionsPerDay: new(2000), Public: new(true),
	})
	require.NoError(t, err)
	assert.Equal(t, domain.BillingCycleYearly, plan.BillingCycle, "plans are yearly by default")
	assert.Equal(t, []domain.TransactionKind{domain.TransactionRepairOrder}, plan.CountedKinds, "repair orders count by default")

	monthly := domain.BillingCycleMonthly
	changed, err := e.Subscriptions.UpdatePlan(ctx, plan.ID, usecase.PlanFields{BillingCycle: &monthly, Price: new(int64(950000))})
	require.NoError(t, err, "nobody uses the plan yet")
	assert.Equal(t, domain.BillingCycleMonthly, changed.BillingCycle)

	payNow(t, e, plan.ID, domain.PaymentChange)

	locked := map[string]usecase.PlanFields{
		"price":        {Price: new(int64(1))},
		"cycle":        {BillingCycle: new(domain.BillingCycleYearly)},
		"garages":      {MaxGarages: new(21)},
		"staff":        {MaxStaff: new(1)},
		"transactions": {MaxTransactionsPerDay: new(1)},
		"features":     {ExcludedFeatures: &[]domain.Feature{domain.FeatureReports}},
		"counted":      {CountedKinds: &[]domain.TransactionKind{domain.TransactionQuote}},
	}
	for name, fields := range locked {
		_, err = e.Subscriptions.UpdatePlan(ctx, plan.ID, fields)
		requireReason(t, err, domain.ReasonPlanHasSubscribers)
		assert.Contains(t, err.Error(), "create a new plan", name)
	}

	// A form that sends every field back unchanged is not a change.
	same := usecase.PlanFields{
		Price: new(int64(950000)), BillingCycle: &monthly, MaxGarages: new(20), MaxStaff: new(200), MaxTransactionsPerDay: new(2000),
		ExcludedFeatures: &plan.ExcludedFeatures, CountedKinds: &plan.CountedKinds, Currency: new("vnd"),
		Name: new("Enterprise plus"), Description: new("for chains"), Public: new(false), Active: new(false), SortOrder: new(99),
	}
	renamed, err := e.Subscriptions.UpdatePlan(ctx, plan.ID, same)
	require.NoError(t, err)
	assert.Equal(t, "Enterprise plus", renamed.Name)
	assert.False(t, renamed.Active, "a plan with subscribers can still be taken off sale")

	// The trial plan always has subscribers and stays tunable.
	tuned, err := e.Subscriptions.UpdatePlan(ctx, "p-trial", usecase.PlanFields{MaxStaff: new(6), TrialDays: new(14)})
	require.NoError(t, err)
	assert.Equal(t, 6, tuned.MaxStaff)
}

func TestTrialLengthFollowsTheTrialPlan(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	e := licensetest.NewEnv()

	require.NoError(t, e.StartTrial(ctx, "early"))

	early, _, err := e.Subscriptions.GetMine(ctx, "early")
	require.NoError(t, err)
	assert.Equal(t, e.Now.AddDate(0, 0, 90), *early.TrialEndAt, "three months by default")

	_, err = e.Subscriptions.UpdatePlan(ctx, "p-trial", usecase.PlanFields{TrialDays: new(14)})
	require.NoError(t, err)

	require.NoError(t, e.StartTrial(ctx, "late"))

	late, _, err := e.Subscriptions.GetMine(ctx, "late")
	require.NoError(t, err)
	assert.Equal(t, e.Now.AddDate(0, 0, 14), *late.TrialEndAt)

	again, _, err := e.Subscriptions.GetMine(ctx, "early")
	require.NoError(t, err)
	assert.Equal(t, early.TrialEndAt, again.TrialEndAt, "a running trial keeps its end")

	_, err = e.Subscriptions.UpdatePlan(ctx, "p-trial", usecase.PlanFields{TrialDays: new(0)})
	require.Error(t, err, "the trial plan needs a length")
	_, err = e.Subscriptions.UpdatePlan(ctx, "p-starter", usecase.PlanFields{TrialDays: new(14)})
	require.Error(t, err, "other plans have no trial")
}

func TestSupportContactDetails(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	e := licensetest.NewEnv()

	phone, mail, zalo := "0900 000 000", "support@vietgara.vn", "0900000000"
	_, err := e.Payments.UpdateSettings(ctx, "admin", usecase.SettingsFields{SupportPhone: &phone, SupportEmail: &mail, SupportZalo: &zalo})
	require.NoError(t, err)

	instructions, _, err := e.Payments.Instructions(ctx)
	require.NoError(t, err)
	assert.Equal(t, phone, instructions.SupportPhone)
	assert.Equal(t, mail, instructions.SupportEmail)
	assert.Equal(t, zalo, instructions.SupportZalo)

	long := "0900000000000000000000000000000000000000000000000000000"
	_, err = e.Payments.UpdateSettings(ctx, "admin", usecase.SettingsFields{SupportPhone: &long})
	require.Error(t, err, "longer than the column")
}

// The trial includes every feature (FR-LIC-01): an admin may tune its length
// and limits but cannot exclude a feature, and a plan with subscribers cannot
// start excluding one.
func TestTrialPlanCannotExcludeFeatures(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	e := licensetest.NewEnv()

	_, err := e.Subscriptions.UpdatePlan(ctx, "p-trial", usecase.PlanFields{ExcludedFeatures: &[]domain.Feature{domain.FeatureReports}})
	requireReason(t, err, apperror.ReasonValidation)

	appErr, ok := apperror.As(err)
	require.True(t, ok)
	require.Len(t, appErr.Details, 1)
	assert.Equal(t, "excludedFeatures", appErr.Details[0].Field, "a 422 on the field, not the database check")

	_, err = e.Subscriptions.UpdatePlan(ctx, "p-trial", usecase.PlanFields{ExcludedFeatures: &[]domain.Feature{}, MaxStaff: new(9)})
	require.NoError(t, err, "no exclusion is what the trial has")

	plan, err := e.Subscriptions.CreatePlan(ctx, usecase.PlanFields{
		Code: new("trial2"), Name: new("T"), MaxGarages: new(1), MaxStaff: new(1), MaxTransactionsPerDay: new(1),
		ExcludedFeatures: &[]domain.Feature{domain.FeatureReports, domain.FeatureInventory, domain.FeatureReports},
	})
	require.NoError(t, err)
	assert.Equal(t, []domain.Feature{domain.FeatureInventory, domain.FeatureReports}, plan.ExcludedFeatures, "in display order, once each")

	_, err = e.Subscriptions.CreatePlan(ctx, usecase.PlanFields{
		Code: new("bad"), Name: new("B"), MaxGarages: new(1), MaxStaff: new(1), MaxTransactionsPerDay: new(1),
		ExcludedFeatures: &[]domain.Feature{"customers"},
	})
	requireReason(t, err, apperror.ReasonValidation)
}

// An entitlement cached before the counted kinds existed is read again from
// the database instead of letting every kind through.
func TestStaleCachedEntitlementsAreReloaded(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	e := licensetest.NewEnv()
	require.NoError(t, e.StartTrial(ctx, "owner"))

	require.NoError(t, e.Cache.Set(ctx, &domain.Entitlements{UserID: "owner", Status: domain.StatusTrial, MaxTransactionsPerDay: 1}))

	got, err := e.Entitlements.Get(ctx, "owner")
	require.NoError(t, err)
	assert.Equal(t, domain.AllTransactionKinds, got.CountedKinds, "the stale entry was replaced")
}

// Editing a plan reaches its subscribers at once: their cached entitlements
// are dropped, so a changed counted kind applies without waiting for the TTL.
func TestEditingAPlanRefreshesItsSubscribersCache(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	e := licensetest.NewEnv()
	require.NoError(t, e.StartTrial(ctx, "owner"))
	require.NoError(t, e.StartTrial(ctx, "other"))

	// Warm the cache: the trial plan counts every kind.
	got, err := e.Entitlements.Get(ctx, "owner")
	require.NoError(t, err)
	assert.True(t, got.CountsTransaction(domain.TransactionQuote))

	_, err = e.Subscriptions.UpdatePlan(ctx, "p-trial", usecase.PlanFields{
		CountedKinds: &[]domain.TransactionKind{domain.TransactionRepairOrder},
	})
	require.NoError(t, err)

	got, err = e.Entitlements.Get(ctx, "owner")
	require.NoError(t, err)
	assert.False(t, got.CountsTransaction(domain.TransactionQuote), "the edit applies at once")

	// A plan nobody uses has nobody to refresh.
	plan, err := e.Subscriptions.CreatePlan(ctx, usecase.PlanFields{
		Code: new("unused"), Name: new("Unused"), MaxGarages: new(1), MaxStaff: new(1), MaxTransactionsPerDay: new(1),
	})
	require.NoError(t, err)
	_, err = e.Subscriptions.UpdatePlan(ctx, plan.ID, usecase.PlanFields{Name: new("Still unused")})
	require.NoError(t, err)
}

// The credit job pages through every owner, so one owner whose expiry fails
// does not hold back the owners after it.
func TestCreditExpiryVisitsEveryOwnerEvenWhenOneFails(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	e := trialOwner(t)
	sub := payNow(t, e, "p-pro", domain.PaymentChange)

	// More ghosts than one page (500), all sorting before "user-1": owners with
	// lapsed credit but no subscription, whose expiry fails.
	expired := e.Now.Add(-time.Hour)
	for i := range 520 {
		e.Store.AddLapsedLot(fmt.Sprintf("a-ghost-%04d", i), 1000, expired)
	}

	_, err := e.Payments.AdjustCredit(ctx, "admin", sub.ID, 5000, "lot")
	require.NoError(t, err)

	e.Now = e.Now.AddDate(1, 1, 0)

	require.Error(t, e.Expiry.Run(ctx), "the ghost owners' failures are reported")

	mine, _, err := e.Subscriptions.GetMine(ctx, "user-1")
	require.NoError(t, err)
	assert.Zero(t, mine.CreditBalance, "user-1, on the second page, was still visited")
}
