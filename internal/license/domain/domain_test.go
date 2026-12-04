package domain_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/license/domain"
	"github.com/viettechno/vietgara-backend/internal/platform/feature"
)

var start = time.Date(2026, 9, 1, 8, 0, 0, 0, time.UTC)

// trialLength is the length of the trial of trialPlan.
const trialLength = 14 * 24 * time.Hour

func trialPlan() *domain.Plan {
	return &domain.Plan{
		ID: "plan-trial", Code: domain.TrialPlanCode, MaxGarages: 1, MaxStaff: 5, MaxTransactionsPerDay: 50,
		TrialDays: 14, Active: true,
	}
}

func proPlan() *domain.Plan {
	return &domain.Plan{
		ID: "plan-pro", Code: "pro", Name: "Pro", Currency: "VND", Public: true, Active: true,
		BillingCycle: domain.BillingCycleMonthly, MaxGarages: 2, MaxStaff: 20, MaxTransactionsPerDay: 100,
		ExcludedFeatures: []domain.Feature{domain.FeatureReports},
	}
}

func TestSubscriptionLifecycleOverTime(t *testing.T) {
	t.Parallel()

	sub := domain.NewTrial("user-1", trialPlan(), start)
	end := start.Add(trialLength)

	require.Equal(t, domain.StatusTrial, sub.Status)
	require.Equal(t, end, *sub.TrialEndAt)

	steps := []struct {
		name         string
		at           time.Time
		wantReminder bool
		wantChanged  bool
		wantStatus   domain.SubscriptionStatus
	}{
		{name: "day 1", at: start.Add(24 * time.Hour), wantStatus: domain.StatusTrial},
		{name: "8 days left", at: end.Add(-8 * 24 * time.Hour), wantStatus: domain.StatusTrial},
		{name: "7 days left: remind", at: end.Add(-7 * 24 * time.Hour), wantReminder: true, wantStatus: domain.StatusTrial},
		{name: "already reminded", at: end.Add(-24 * time.Hour), wantStatus: domain.StatusTrial},
		{name: "expired: grace", at: end, wantChanged: true, wantStatus: domain.StatusPastDue},
		{name: "still in grace", at: end.Add(6 * 24 * time.Hour), wantStatus: domain.StatusPastDue},
		{name: "grace over", at: end.Add(domain.GracePeriod), wantChanged: true, wantStatus: domain.StatusSuspended},
		{name: "suspended stays", at: end.Add(30 * 24 * time.Hour), wantStatus: domain.StatusSuspended},
	}

	for _, step := range steps {
		reminder := sub.NeedsExpiryReminder(step.at, domain.ExpiringSoonWindow)
		assert.Equal(t, step.wantReminder, reminder, step.name)

		if reminder {
			sub.MarkReminded()
		}

		assert.Equal(t, step.wantChanged, sub.Expire(step.at, domain.GracePeriod), step.name)
		assert.Equal(t, step.wantStatus, sub.Status, step.name)
	}

	renewedAt := end.Add(40 * 24 * time.Hour)
	sub.Apply(proPlan(), domain.PaymentChange, 599000, renewedAt)
	assert.Equal(t, domain.StatusActive, sub.Status)
	assert.Equal(t, renewedAt.AddDate(0, 1, 0), sub.CurrentPeriodEnd)
	assert.Nil(t, sub.GracePeriodEnd)
	assert.Nil(t, sub.TrialEndAt)
}

func TestChangePlanAndExtend(t *testing.T) {
	t.Parallel()

	sub := domain.NewTrial("user-1", trialPlan(), start)

	trial := domain.NewTrial("user-2", trialPlan(), start)
	require.NoError(t, trial.Extend(3, start))
	assert.Equal(t, start.Add(trialLength+72*time.Hour), trial.CurrentPeriodEnd)
	assert.Equal(t, trial.CurrentPeriodEnd, *trial.TrialEndAt)

	late := start.Add(60 * 24 * time.Hour)
	trial.Expire(late, domain.GracePeriod)
	require.Equal(t, domain.StatusSuspended, trial.Status)
	require.NoError(t, trial.Extend(10, late))
	assert.Equal(t, domain.StatusActive, trial.Status)
	assert.Equal(t, late.Add(10*24*time.Hour), trial.CurrentPeriodEnd)

	require.ErrorIs(t, trial.Extend(0, late), domain.ErrInvalidExtension)
	require.ErrorIs(t, trial.Extend(400, late), domain.ErrInvalidExtension)

	sub.Status = domain.StatusCancelled
	require.ErrorIs(t, sub.Extend(1, start), domain.ErrSubscriptionCancelled)
	assert.False(t, sub.Expire(start.AddDate(2, 0, 0), domain.GracePeriod))
	assert.False(t, sub.NeedsExpiryReminder(sub.CurrentPeriodEnd.Add(-time.Hour), domain.ExpiringSoonWindow))
}

func TestStatusAccess(t *testing.T) {
	t.Parallel()

	for status, want := range map[domain.SubscriptionStatus][2]bool{
		domain.StatusTrial: {true, true}, domain.StatusActive: {true, true}, domain.StatusPastDue: {true, false},
		domain.StatusSuspended: {false, false}, domain.StatusCancelled: {false, false},
	} {
		assert.Equal(t, want[0], status.AllowsReads(), status)
		assert.Equal(t, want[1], status.AllowsWrites(), status)
	}
}

func TestEntitlements(t *testing.T) {
	t.Parallel()

	sub := domain.NewTrial("user-1", proPlan(), start)
	e := domain.NewEntitlements(sub)

	assert.Equal(t, []domain.Feature{domain.FeatureReports}, e.ExcludedFeatures)
	assert.Equal(t, []domain.Feature{domain.FeatureInventory, domain.FeatureReceivables, domain.FeatureBooking}, e.Features())
	assert.True(t, e.Includes(domain.FeatureInventory))
	assert.False(t, e.Includes(domain.FeatureReports))
	assert.True(t, e.Includes(feature.Core), "core is always included")
	assert.False(t, e.ReadOnly())

	for limit, count := range map[domain.LimitType]int{domain.LimitGarages: 1, domain.LimitStaff: 19, domain.LimitTransactions: 99} {
		ok, err := e.WithinLimit(limit, count)
		require.NoError(t, err)
		assert.True(t, ok, limit)
		ok, _ = e.WithinLimit(limit, count+1)
		assert.False(t, ok, limit)
	}

	_, err := e.WithinLimit("max_bays", 1)
	require.ErrorIs(t, err, domain.ErrUnknownLimit)

	sub.Status = domain.StatusSuspended
	locked := domain.NewEntitlements(sub)
	assert.Empty(t, locked.Features(), "a locked subscription uses no feature")
	assert.Equal(t, []domain.Feature{domain.FeatureReports}, locked.ExcludedFeatures)
	assert.True(t, locked.ReadOnly())
}

func TestPlanFeatures(t *testing.T) {
	t.Parallel()

	p := proPlan()
	assert.Equal(t, []domain.Feature{domain.FeatureInventory, domain.FeatureReceivables, domain.FeatureBooking}, p.Features())
	assert.True(t, p.Includes(domain.FeatureInventory))
	assert.False(t, p.Includes(domain.FeatureReports))
	assert.False(t, p.Includes("quotes"), "only catalogue features are included or excluded")

	assert.Equal(t, domain.AllFeatures, (&domain.Plan{}).Features(), "a plan without exclusions has every feature")
}

func TestPlanValidation(t *testing.T) {
	t.Parallel()

	require.NoError(t, proPlan().Validate())
	assert.True(t, proPlan().Selectable())
	assert.False(t, trialPlan().Selectable())
	assert.True(t, domain.BillingCycleYearly.IsValid())
	assert.False(t, domain.BillingCycle("weekly").IsValid())
	assert.False(t, domain.Feature("x").IsValid())

	mutations := map[string]func(p *domain.Plan){
		"code":                         func(p *domain.Plan) { p.Code = "Bad Code" },
		"name":                         func(p *domain.Plan) { p.Name = " " },
		"price":                        func(p *domain.Plan) { p.Price = -1 },
		"currency":                     func(p *domain.Plan) { p.Currency = "VN" },
		"billingCycle":                 func(p *domain.Plan) { p.BillingCycle = "weekly" },
		"limits.maxGarages":            func(p *domain.Plan) { p.MaxGarages = 0 },
		"limits.maxStaff":              func(p *domain.Plan) { p.MaxStaff = -1 },
		"limits.maxTransactionsPerDay": func(p *domain.Plan) { p.MaxTransactionsPerDay = 0 },
		"excludedFeatures":             func(p *domain.Plan) { p.ExcludedFeatures = []domain.Feature{"x"} },
	}

	for field, mutate := range mutations {
		p := proPlan()
		mutate(p)
		err := p.Validate()
		require.ErrorIs(t, err, domain.InvalidPlanError(field))
		assert.Contains(t, err.Error(), field)
	}

	assert.Equal(t, []domain.Feature{domain.FeatureInventory, domain.FeatureReports},
		feature.Normalize([]domain.Feature{domain.FeatureReports, "bogus", domain.FeatureInventory, domain.FeatureReports}))
}

func TestPlanValidationOfExcludedFeatures(t *testing.T) {
	t.Parallel()

	for name, excluded := range map[string][]domain.Feature{
		"core":        {feature.Core},
		"old feature": {"customers"},
		"empty":       {""},
	} {
		p := proPlan()
		p.ExcludedFeatures = excluded
		require.ErrorIs(t, p.Validate(), domain.InvalidPlanError("excludedFeatures"), name)
	}

	p := proPlan()
	p.ExcludedFeatures = []domain.Feature{domain.FeatureInventory, domain.FeatureReceivables, domain.FeatureReports}
	require.NoError(t, p.Validate(), "a plan may exclude every feature")

	trial := trialPlan()
	trial.Name, trial.Currency, trial.BillingCycle = "Trial", "VND", domain.BillingCycleMonthly
	require.NoError(t, trial.Validate())

	trial.ExcludedFeatures = []domain.Feature{domain.FeatureReports}
	require.ErrorIs(t, trial.Validate(), domain.InvalidPlanError("excludedFeatures"), "the trial includes every feature")
}

func activeSubscription(paid, balance int64) *domain.Subscription {
	pro := proPlan()
	pro.Price = 600000

	return &domain.Subscription{
		UserID: "user-1", PlanID: pro.ID, Plan: pro, Status: domain.StatusActive,
		CurrentPeriodStart: start, CurrentPeriodEnd: start.AddDate(0, 0, 30), PeriodPaidAmount: paid, CreditBalance: balance,
	}
}

func TestQuotePayment(t *testing.T) {
	t.Parallel()

	chain := &domain.Plan{ID: "p-chain", Code: "chain", Price: 1490000, BillingCycle: domain.BillingCycleMonthly, Public: true, Active: true}
	cheap := &domain.Plan{ID: "p-cheap", Code: "cheap", Price: 100000, BillingCycle: domain.BillingCycleMonthly, Public: true, Active: true}

	tests := []struct {
		name string
		sub  *domain.Subscription
		plan *domain.Plan
		kind domain.PaymentKind
		at   time.Time
		want domain.Quote
	}{
		{
			name: "an upgrade halfway through the period credits the unused days",
			sub:  activeSubscription(600000, 0), plan: chain, kind: domain.PaymentChange, at: start.AddDate(0, 0, 15),
			want: domain.Quote{
				QuotedAmount: 1490000, CreditApplied: 300000, AmountDue: 1190000, PeriodDays: 30, UnusedDays: 15, UnusedCredit: 300000,
			},
		},
		{
			name: "a downgrade's surplus becomes credit",
			sub:  activeSubscription(600000, 50000), plan: cheap, kind: domain.PaymentChange, at: start.AddDate(0, 0, 15),
			want: domain.Quote{
				QuotedAmount: 100000, CreditApplied: 100000, AmountDue: 0, CreditSurplus: 250000, PeriodDays: 30, UnusedDays: 15,
				UnusedCredit: 300000,
			},
		},
		{
			name: "whole days only, floored to the dong",
			sub:  activeSubscription(100000, 0), plan: chain, kind: domain.PaymentChange, at: start.Add(10*24*time.Hour + 5*time.Hour),
			want: domain.Quote{QuotedAmount: 1490000, CreditApplied: 63333, AmountDue: 1426667, PeriodDays: 30, UnusedDays: 19, UnusedCredit: 63333},
		},
		{
			name: "after the period ended nothing is unused",
			sub:  activeSubscription(600000, 0), plan: chain, kind: domain.PaymentChange, at: start.AddDate(0, 0, 40),
			want: domain.Quote{QuotedAmount: 1490000, AmountDue: 1490000, PeriodDays: 30},
		},
		{
			name: "a trial paid nothing, so nothing is credited",
			sub:  domain.NewTrial("user-1", trialPlan(), start), plan: chain, kind: domain.PaymentChange, at: start.AddDate(0, 0, 3),
			want: domain.Quote{QuotedAmount: 1490000, AmountDue: 1490000, PeriodDays: 14, UnusedDays: 11},
		},
		{
			name: "a renewal does not cut the period short: only the balance applies",
			sub:  activeSubscription(600000, 100000), plan: activeSubscription(0, 0).Plan, kind: domain.PaymentRenew,
			at:   start.AddDate(0, 0, 25),
			want: domain.Quote{QuotedAmount: 600000, CreditApplied: 100000, AmountDue: 500000, PeriodDays: 30, UnusedDays: 5},
		},
	}

	for _, tt := range tests {
		assert.Equal(t, tt.want, domain.QuotePayment(tt.sub, tt.plan, tt.kind, tt.sub.CreditBalance, tt.at), tt.name)
	}
}

func TestApplyPayment(t *testing.T) {
	t.Parallel()

	chain := &domain.Plan{ID: "p-chain", Code: "chain", Price: 1490000, BillingCycle: domain.BillingCycleMonthly, Public: true, Active: true}
	now := start.AddDate(0, 0, 10)

	t.Run("a change starts a new period at approval", func(t *testing.T) {
		t.Parallel()

		sub := activeSubscription(600000, 0)
		sub.Apply(chain, domain.PaymentChange, 1490000, now)
		assert.Equal(t, "p-chain", sub.PlanID)
		assert.Equal(t, now, sub.CurrentPeriodStart)
		assert.Equal(t, now.AddDate(0, 1, 0), sub.CurrentPeriodEnd)
		assert.Equal(t, int64(1490000), sub.PeriodPaidAmount)
		assert.Equal(t, domain.StatusActive, sub.Status)
	})

	t.Run("a trial becomes active and loses its unused days", func(t *testing.T) {
		t.Parallel()

		sub := domain.NewTrial("user-1", trialPlan(), start)
		sub.Apply(chain, domain.PaymentChange, 1490000, now)
		assert.Equal(t, domain.StatusActive, sub.Status)
		assert.Nil(t, sub.TrialEndAt)
		assert.Equal(t, now.AddDate(0, 1, 0), sub.CurrentPeriodEnd)
	})

	t.Run("a renewal extends the running period from its old end", func(t *testing.T) {
		t.Parallel()

		sub := activeSubscription(600000, 0)
		oldEnd := sub.CurrentPeriodEnd
		sub.Apply(sub.Plan, domain.PaymentRenew, 600000, now)
		assert.Equal(t, start, sub.CurrentPeriodStart, "the running period continues")
		assert.Equal(t, oldEnd.AddDate(0, 1, 0), sub.CurrentPeriodEnd)
		assert.Equal(t, int64(1200000), sub.PeriodPaidAmount)
	})

	t.Run("a renewal after expiry restarts from approval and reactivates", func(t *testing.T) {
		t.Parallel()

		sub := activeSubscription(600000, 0)
		sub.Status = domain.StatusSuspended
		late := start.AddDate(0, 3, 0)
		sub.Apply(sub.Plan, domain.PaymentRenew, 600000, late)
		assert.Equal(t, domain.StatusActive, sub.Status)
		assert.Equal(t, late, sub.CurrentPeriodStart)
		assert.Equal(t, int64(600000), sub.PeriodPaidAmount)
		assert.Nil(t, sub.GracePeriodEnd)
	})
}

func TestReference(t *testing.T) {
	t.Parallel()

	seen := map[string]bool{}

	for range 50 {
		ref := domain.NewReference()
		assert.Regexp(t, `^VG-[A-HJ-NP-Z2-9]{6}$`, ref)
		seen[ref] = true
	}

	assert.Greater(t, len(seen), 40)
}

func TestPaymentKindAndStatus(t *testing.T) {
	t.Parallel()

	assert.True(t, domain.PaymentChange.IsValid())
	assert.False(t, domain.PaymentKind("x").IsValid())
	assert.True(t, domain.PaymentAwaitingPayment.Open())
	assert.True(t, domain.PaymentSubmitted.Open())
	assert.False(t, domain.PaymentApproved.Open())

	settings := domain.PaymentSettings{BankName: "VCB", QRFileID: "f-1"}
	assert.Equal(t, "VCB", settings.Instructions().BankName)
	assert.Equal(t, "f-1", settings.Instructions().QRFileID)
}

func TestPlanValidateTrialDaysAndKinds(t *testing.T) {
	t.Parallel()

	valid := func(mod func(p *domain.Plan)) error {
		p := &domain.Plan{
			Code: "pro", Name: "Pro", Currency: "VND", BillingCycle: domain.BillingCycleYearly,
			MaxGarages: 1, MaxStaff: 1, MaxTransactionsPerDay: 1, CountedKinds: []domain.TransactionKind{domain.TransactionRepairOrder},
		}
		mod(p)

		return p.Validate()
	}

	require.NoError(t, valid(func(*domain.Plan) {}))
	require.NoError(t, valid(func(p *domain.Plan) { p.Code, p.TrialDays = domain.TrialPlanCode, 60 }), "the trial plan has trial days")
	require.Error(t, valid(func(p *domain.Plan) { p.Code = domain.TrialPlanCode }), "the trial plan needs trial days")
	require.Error(t, valid(func(p *domain.Plan) { p.Code, p.TrialDays = domain.TrialPlanCode, domain.MaxTrialDays+1 }), "too long a trial")
	require.Error(t, valid(func(p *domain.Plan) { p.TrialDays = 14 }), "only the trial plan has trial days")
	require.Error(t, valid(func(p *domain.Plan) { p.CountedKinds = []domain.TransactionKind{"invoice"} }), "an unknown kind")
	require.NoError(t, valid(func(p *domain.Plan) { p.CountedKinds = nil }), "a plan may count nothing")
}

func TestNewTrialLastsTheTrialPlansDays(t *testing.T) {
	t.Parallel()

	plan := trialPlan()
	plan.TrialDays = 60

	sub := domain.NewTrial("user-1", plan, start)
	assert.Equal(t, start.AddDate(0, 0, 60), *sub.TrialEndAt)
	assert.Equal(t, *sub.TrialEndAt, sub.CurrentPeriodEnd)
}

func TestCountsTransaction(t *testing.T) {
	t.Parallel()

	plan := &domain.Plan{CountedKinds: []domain.TransactionKind{domain.TransactionRepairOrder}}
	assert.True(t, plan.CountsTransaction(domain.TransactionRepairOrder))
	assert.False(t, plan.CountsTransaction(domain.TransactionQuote))

	sub := &domain.Subscription{Status: domain.StatusActive, Plan: plan}
	e := domain.NewEntitlements(sub)
	assert.True(t, e.CountsTransaction(domain.TransactionRepairOrder))
	assert.False(t, e.CountsTransaction(domain.TransactionSettlement))
}

func TestQuotePaymentCountsOnlyTheCreditGiven(t *testing.T) {
	t.Parallel()

	plan := &domain.Plan{ID: "p", Code: "pro", Price: 600000, BillingCycle: domain.BillingCycleYearly, Public: true, Active: true}
	sub := activeSubscription(600000, 500000)

	// The balance still shows 500,000 but all of it lapsed: nothing applies.
	q := domain.QuotePayment(sub, plan, domain.PaymentRenew, 0, start.AddDate(0, 0, 25))
	assert.Zero(t, q.CreditApplied)
	assert.Equal(t, int64(600000), q.AmountDue)

	q = domain.QuotePayment(sub, plan, domain.PaymentRenew, 200000, start.AddDate(0, 0, 25))
	assert.Equal(t, int64(200000), q.CreditApplied)
	assert.Equal(t, int64(400000), q.AmountDue)
}

func TestSameTerms(t *testing.T) {
	t.Parallel()

	base := func() *domain.Plan {
		return &domain.Plan{
			Price: 100, Currency: "VND", BillingCycle: domain.BillingCycleYearly, MaxGarages: 1, MaxStaff: 5, MaxTransactionsPerDay: 50,
			CountedKinds:     []domain.TransactionKind{domain.TransactionRepairOrder, domain.TransactionQuote},
			ExcludedFeatures: []domain.Feature{domain.FeatureInventory, domain.FeatureReports},
		}
	}

	assert.True(t, base().SameTerms(base()))

	other := base()
	other.Name, other.Description, other.Public, other.Active, other.SortOrder = "x", "y", true, true, 9
	assert.True(t, base().SameTerms(other), "name, description, visibility, availability and order are not terms")

	lower := base()
	lower.Currency = "vnd"
	assert.True(t, base().SameTerms(lower), "the case of the currency is not a term")

	reordered := base()
	reordered.CountedKinds = []domain.TransactionKind{domain.TransactionQuote, domain.TransactionRepairOrder}
	reordered.ExcludedFeatures = []domain.Feature{domain.FeatureReports, domain.FeatureInventory, domain.FeatureReports}
	assert.True(t, base().SameTerms(reordered), "the order of kinds and features is not a term")

	changes := map[string]func(p *domain.Plan){
		"price":    func(p *domain.Plan) { p.Price++ },
		"currency": func(p *domain.Plan) { p.Currency = "USD" },
		"cycle":    func(p *domain.Plan) { p.BillingCycle = domain.BillingCycleMonthly },
		"garages":  func(p *domain.Plan) { p.MaxGarages++ },
		"staff":    func(p *domain.Plan) { p.MaxStaff++ },
		"daily":    func(p *domain.Plan) { p.MaxTransactionsPerDay++ },
		"kinds":    func(p *domain.Plan) { p.CountedKinds = []domain.TransactionKind{domain.TransactionRepairOrder} },
		"features": func(p *domain.Plan) { p.ExcludedFeatures = []domain.Feature{domain.FeatureInventory} },
	}
	for name, change := range changes {
		p := base()
		change(p)
		assert.False(t, base().SameTerms(p), name)
	}
}

func TestRegainsFeature(t *testing.T) {
	t.Parallel()

	with := &domain.Plan{}
	without := &domain.Plan{ExcludedFeatures: []domain.Feature{domain.FeatureInventory}}
	other := &domain.Plan{ExcludedFeatures: []domain.Feature{domain.FeatureReports}}

	assert.True(t, domain.RegainsFeature(without, with, domain.FeatureInventory))
	assert.True(t, domain.RegainsFeature(without, other, domain.FeatureInventory))
	assert.False(t, domain.RegainsFeature(with, without, domain.FeatureInventory), "losing it")
	assert.False(t, domain.RegainsFeature(with, with, domain.FeatureInventory), "always had it")
	assert.False(t, domain.RegainsFeature(without, without, domain.FeatureInventory), "still without it")
	assert.False(t, domain.RegainsFeature(without, with, domain.FeatureReports), "another feature")
	assert.False(t, domain.RegainsFeature(nil, with, domain.FeatureInventory))
	assert.False(t, domain.RegainsFeature(without, nil, domain.FeatureInventory))
}
