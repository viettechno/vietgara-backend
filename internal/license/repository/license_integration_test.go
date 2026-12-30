//go:build integration

package repository_test

import (
	"database/sql"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/license/domain"
	"github.com/viettechno/vietgara-backend/internal/license/repository"
	"github.com/viettechno/vietgara-backend/internal/license/usecase"
	dbpkg "github.com/viettechno/vietgara-backend/internal/platform/db"
	"github.com/viettechno/vietgara-backend/internal/platform/db/pgtest"
)

// startLicenseDB boots Postgres with every migration applied and returns a
// pool of a login in vietgara_app plus the superuser connection.
func startLicenseDB(t *testing.T) (*dbpkg.Pool, *sql.DB) {
	t.Helper()

	pg := pgtest.StartMigrated(t)

	return pg.AppPool(t), pg.Admin
}

func TestLicenseRepositoriesOnPostgres(t *testing.T) {
	pool, admin := startLicenseDB(t)
	ctx := t.Context()

	plans := repository.NewPostgresPlanRepository(pool)
	subs := repository.NewPostgresRepository(pool)

	public, err := plans.ListPublic(ctx)
	require.NoError(t, err)
	require.Len(t, public, 3, "seeded starter, professional and chain")
	assert.Equal(t, 3, public[1].MaxGarages)
	assert.Equal(t, domain.BillingCycleYearly, public[1].BillingCycle)
	assert.Empty(t, public[0].ExcludedFeatures, "no plan sold excludes anything")
	assert.Equal(t, domain.AllFeatures, public[0].Features(), "every plan has every feature")
	assert.Equal(t, []domain.TransactionKind{domain.TransactionRepairOrder}, public[1].CountedKinds)

	plan := &domain.Plan{
		Code: "garage-plus", Name: "Garage+", Currency: "VND", BillingCycle: domain.BillingCycleYearly,
		MaxGarages: 3, MaxStaff: 10, MaxTransactionsPerDay: 200, CountedKinds: []domain.TransactionKind{domain.TransactionQuote},
		ExcludedFeatures: []domain.Feature{domain.FeatureReports},
		Public:           true, Active: true,
	}
	require.NoError(t, plans.Create(ctx, plan))
	require.ErrorIs(t, plans.Create(ctx, plan), domain.ErrPlanCodeTaken)

	plan.Active = false
	plan.ExcludedFeatures = []domain.Feature{domain.FeatureInventory, domain.FeatureReceivables}
	require.NoError(t, plans.Update(ctx, plan))

	stored, err := plans.FindByCode(ctx, "garage-plus")
	require.NoError(t, err)
	assert.False(t, stored.Active)
	assert.Equal(t, []domain.TransactionKind{domain.TransactionQuote}, stored.CountedKinds)
	assert.Zero(t, stored.TrialDays)
	assert.Equal(t, []domain.Feature{domain.FeatureInventory, domain.FeatureReceivables}, stored.ExcludedFeatures)
	assert.Equal(t, []domain.Feature{domain.FeatureReports, domain.FeatureBooking}, stored.Features())

	trial, err := plans.FindByCode(ctx, domain.TrialPlanCode)
	require.NoError(t, err)
	assert.Equal(t, 90, trial.TrialDays, "the trial lasts three months")

	subscribers, err := plans.CountSubscribers(ctx, trial.ID)
	require.NoError(t, err)
	assert.Zero(t, subscribers)

	userID := uuid.NewString()
	_, err = admin.ExecContext(ctx, `INSERT INTO users (id, email, full_name) VALUES ($1, 'Owner@Example.com', 'Minh')`, userID)
	require.NoError(t, err)

	sub := domain.NewTrial(userID, trial, time.Now().UTC())
	inserted, err := subs.CreateIfAbsent(ctx, sub)
	require.NoError(t, err)
	require.True(t, inserted)
	assert.Equal(t, 90*24*time.Hour, sub.TrialEndAt.Sub(sub.CurrentPeriodStart))

	subscribers, err = plans.CountSubscribers(ctx, trial.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, subscribers)

	owners, err := plans.ListSubscriberIDs(ctx, trial.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{userID}, owners)

	inserted, err = subs.CreateIfAbsent(ctx, domain.NewTrial(userID, trial, time.Now().UTC()))
	require.NoError(t, err)
	assert.False(t, inserted)

	locked, err := subs.LockByUserID(ctx, userID)
	require.NoError(t, err)
	require.NoError(t, locked.Extend(5, time.Now().UTC()))
	require.NoError(t, subs.Update(ctx, locked))

	// The trial plus the 5 days of the extension ends before this.
	due, err := subs.ListUserIDsDueBefore(ctx, time.Now().AddDate(0, 0, trial.TrialDays+30))
	require.NoError(t, err)
	assert.Contains(t, due, userID)

	page, err := subs.Search(ctx, usecase.SubscriptionFilter{Query: "owner@", Status: domain.StatusTrial, Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.Equal(t, 1, page.Total)
	assert.Equal(t, "Minh", page.Items[0].FullName)
}

// Release 12.1: a plan stores the features it excludes. The seeded plans
// exclude none, the trial cannot exclude any, the write-only entitlements table
// is gone, and a feature added to the enum later is included in every plan
// without touching a row.
func TestPlanExcludedFeaturesOnPostgres(t *testing.T) {
	pool, admin := startLicenseDB(t)
	ctx := t.Context()
	plans := repository.NewPostgresPlanRepository(pool)

	all, err := plans.ListAll(ctx)
	require.NoError(t, err)
	require.Len(t, all, 4, "trial, starter, professional and chain")

	for _, p := range all {
		assert.Empty(t, p.ExcludedFeatures, p.Code)
		assert.Equal(t, domain.AllFeatures, p.Features(), p.Code)
	}

	var excluded int
	require.NoError(t, admin.QueryRowContext(ctx, `SELECT count(*) FROM plans WHERE cardinality(excluded_features) > 0`).Scan(&excluded))
	assert.Zero(t, excluded)

	var (
		entitlements sql.NullString
		features     int
	)

	require.NoError(t, admin.QueryRowContext(ctx, `SELECT to_regclass('public.entitlements')::text`).Scan(&entitlements))
	assert.False(t, entitlements.Valid, "the entitlements table is dropped")
	require.NoError(t, admin.QueryRowContext(ctx,
		`SELECT count(*) FROM information_schema.columns WHERE table_name = 'plans' AND column_name = 'features'`).Scan(&features))
	assert.Zero(t, features, "plans.features is replaced by plans.excluded_features")

	// The trial includes every feature, in the database as in the domain.
	_, err = admin.ExecContext(ctx, `UPDATE plans SET excluded_features = '{reports}' WHERE code = 'trial'`)
	require.ErrorContains(t, err, "plans_trial_includes_all")

	// A plan that excludes two of the features keeps the others.
	_, err = admin.ExecContext(ctx, `UPDATE plans SET excluded_features = '{receivables,reports}' WHERE code = 'starter'`)
	require.NoError(t, err)

	starter, err := plans.FindByCode(ctx, "starter")
	require.NoError(t, err)
	assert.Equal(t, []domain.Feature{domain.FeatureReceivables, domain.FeatureReports}, starter.ExcludedFeatures)
	assert.Equal(t, []domain.Feature{domain.FeatureInventory, domain.FeatureBooking}, starter.Features())

	// A new feature of a later release: ALTER TYPE ADD VALUE, no row changes.
	// Plans read as before, and the catalogue (in code) is what grows.
	_, err = admin.ExecContext(ctx, `ALTER TYPE plan_feature ADD VALUE IF NOT EXISTS 'qa_future_feature'`)
	require.NoError(t, err)

	again, err := plans.FindByCode(ctx, "starter")
	require.NoError(t, err)
	assert.Equal(t, starter.ExcludedFeatures, again.ExcludedFeatures)

	pro, err := plans.FindByCode(ctx, "professional")
	require.NoError(t, err)
	assert.Empty(t, pro.ExcludedFeatures, "a plan that excludes nothing includes the new feature too")
}

func TestPaymentRepositoryOnPostgres(t *testing.T) {
	pool, admin := startLicenseDB(t)
	ctx := t.Context()

	plans := repository.NewPostgresPlanRepository(pool)
	subs := repository.NewPostgresRepository(pool)

	trial, err := plans.FindByCode(ctx, domain.TrialPlanCode)
	require.NoError(t, err)

	pro, err := plans.FindByCode(ctx, "professional")
	require.NoError(t, err)

	userID := uuid.NewString()
	_, err = admin.ExecContext(ctx, `INSERT INTO users (id, email, full_name) VALUES ($1, 'payer@example.com', 'Payer')`, userID)
	require.NoError(t, err)

	sub := domain.NewTrial(userID, trial, time.Now().UTC())
	_, err = subs.CreateIfAbsent(ctx, sub)
	require.NoError(t, err)

	stored, err := subs.FindByUserID(ctx, userID)
	require.NoError(t, err)

	t.Run("a request is quoted once per owner", func(t *testing.T) {
		req := &domain.PlanPaymentRequest{
			UserID: userID, SubscriptionID: stored.ID, Kind: domain.PaymentChange, PlanID: pro.ID,
			Status: domain.PaymentAwaitingPayment, Reference: domain.NewReference(), QuotedAmount: pro.Price, AmountDue: pro.Price,
			PeriodDays: 14, UnusedDays: 10, Instructions: domain.PaymentInstructions{BankName: "VCB"},
		}
		require.NoError(t, subs.CreateRequest(ctx, req))
		assert.NotEmpty(t, req.ID)

		again := *req
		again.Reference = domain.NewReference()
		require.ErrorIs(t, subs.CreateRequest(ctx, &again), domain.ErrRequestAlreadyOpen)

		open, err := subs.FindOpenRequest(ctx, userID)
		require.NoError(t, err)
		assert.Equal(t, req.ID, open.ID)
		assert.Equal(t, pro.Code, open.Plan.Code)
		assert.Equal(t, "VCB", open.Instructions.BankName)

		found, err := subs.OpenRequests(ctx, []string{stored.ID})
		require.NoError(t, err)
		assert.Contains(t, found, stored.ID)

		_, err = subs.FindRequest(ctx, "not-a-uuid")
		require.ErrorIs(t, err, domain.ErrPaymentRequestNotFound)
	})

	t.Run("a declaration is stored and reviewed", func(t *testing.T) {
		req, err := subs.FindOpenRequest(ctx, userID)
		require.NoError(t, err)

		amount, now := pro.Price-1000, time.Now().UTC()
		req.PayerName, req.TransferredAmount, req.AmountMismatch = "Payer", &amount, true
		req.Status, req.SubmittedAt = domain.PaymentSubmitted, &now
		require.NoError(t, subs.SaveRequest(ctx, req))

		count, oldest, err := subs.WaitingForReview(ctx)
		require.NoError(t, err)
		assert.Equal(t, 1, count)
		assert.WithinDuration(t, now, oldest, time.Minute)

		page, err := subs.SearchRequests(ctx, usecase.ReviewFilter{Status: domain.PaymentSubmitted, Query: "payer@", Page: 1, PageSize: 10})
		require.NoError(t, err)
		require.Equal(t, 1, page.Total)

		mine, err := subs.ListRequests(ctx, userID, "")
		require.NoError(t, err)
		require.Len(t, mine, 1)
		require.NotNil(t, mine[0].TransferredAmount)
		assert.Equal(t, amount, *mine[0].TransferredAmount)
	})

	t.Run("the credit ledger and the settings", func(t *testing.T) {
		require.NoError(t, subs.AddCreditEntry(ctx, &domain.CreditEntry{
			UserID: userID, Kind: domain.CreditEarned, Amount: 5000, BalanceAfter: 5000, Note: "unused",
		}))

		entries, err := subs.ListCredit(ctx, userID)
		require.NoError(t, err)
		require.Len(t, entries, 1)
		assert.Equal(t, int64(5000), entries[0].BalanceAfter)

		// The entries of one approval share a created_at: the order they were
		// written in decides, newest first.
		same := time.Now().UTC()
		for _, balance := range []int64{7000, 6000, 1000} {
			_, execErr := admin.ExecContext(ctx, `INSERT INTO credit_ledger (user_id, kind, amount, balance_after, created_at)
				VALUES ($1, 'adjustment', 1, $2, $3)`, userID, balance, same)
			require.NoError(t, execErr)
		}

		ordered, err := subs.ListCredit(ctx, userID)
		require.NoError(t, err)
		require.Len(t, ordered, 4)
		assert.Equal(t, []int64{1000, 6000, 7000}, []int64{ordered[0].BalanceAfter, ordered[1].BalanceAfter, ordered[2].BalanceAfter}, "newest written first, whatever the ids")

		settings, err := subs.Settings(ctx)
		require.NoError(t, err)

		settings.BankName = "Vietcombank"
		require.NoError(t, subs.SaveSettings(ctx, settings, ""))

		settings, err = subs.Settings(ctx)
		require.NoError(t, err)
		assert.Equal(t, "Vietcombank", settings.BankName)

		now := time.Now().UTC()
		claimed, err := subs.ClaimReviewReminder(ctx, now, 24*time.Hour)
		require.NoError(t, err)
		assert.True(t, claimed)

		claimed, err = subs.ClaimReviewReminder(ctx, now.Add(time.Hour), 24*time.Hour)
		require.NoError(t, err)
		assert.False(t, claimed, "once a day")

		claimed, err = subs.ClaimReviewReminder(ctx, now.Add(25*time.Hour), 24*time.Hour)
		require.NoError(t, err)
		assert.True(t, claimed)
	})
}

func TestCreditLotsOnPostgres(t *testing.T) {
	pool, admin := startLicenseDB(t)
	ctx := t.Context()
	subs := repository.NewPostgresRepository(pool)

	lotUser := uuid.NewString()
	_, err := admin.ExecContext(ctx, `INSERT INTO users (id, email, full_name) VALUES ($1, 'lots@example.com', 'Lots')`, lotUser)
	require.NoError(t, err)

	now := time.Now().UTC()
	lot := func(amount int64, expires time.Time) {
		require.NoError(t, subs.AddCreditEntry(ctx, &domain.CreditEntry{
			UserID: lotUser, Kind: domain.CreditEarned, Amount: amount, BalanceAfter: amount,
			ExpiresAt: &expires, Remaining: amount,
		}))
	}

	lot(300000, now.AddDate(0, 6, 0)) // later
	lot(500000, now.AddDate(0, 2, 0)) // sooner, written second
	lot(100000, now.Add(-time.Hour))  // already lapsed

	available, err := subs.AvailableCredit(ctx, lotUser, now)
	require.NoError(t, err)
	assert.Equal(t, int64(800000), available, "the lapsed lot does not count")

	next, err := subs.NextCreditExpiry(ctx, lotUser, now)
	require.NoError(t, err)
	require.NotNil(t, next)
	assert.WithinDuration(t, now.AddDate(0, 2, 0), *next, time.Second)

	require.ErrorIs(t, subs.TakeCredit(ctx, lotUser, 900000, now), domain.ErrCreditExpired)

	after, err := subs.AvailableCredit(ctx, lotUser, now)
	require.NoError(t, err)
	assert.Equal(t, int64(800000), after, "a refused take changes nothing")

	require.NoError(t, subs.TakeCredit(ctx, lotUser, 600000, now))

	var sooner, later int64
	require.NoError(t, admin.QueryRowContext(ctx, `SELECT remaining FROM credit_ledger WHERE user_id = $1 AND amount = 500000`, lotUser).Scan(&sooner))
	require.NoError(t, admin.QueryRowContext(ctx, `SELECT remaining FROM credit_ledger WHERE user_id = $1 AND amount = 300000`, lotUser).Scan(&later))
	assert.Zero(t, sooner, "the sooner lot is used first")
	assert.Equal(t, int64(200000), later)

	users, err := subs.UsersWithLapsedCredit(ctx, now, "", 10)
	require.NoError(t, err)
	assert.Equal(t, []string{lotUser}, users)

	users, err = subs.UsersWithLapsedCredit(ctx, now, lotUser, 10)
	require.NoError(t, err)
	assert.Empty(t, users, "paging continues after the last user seen")

	lapsed, err := subs.LapseCredit(ctx, lotUser, now)
	require.NoError(t, err)
	assert.Equal(t, int64(100000), lapsed)

	lapsed, err = subs.LapseCredit(ctx, lotUser, now)
	require.NoError(t, err)
	assert.Zero(t, lapsed, "lapsing is done once")

	users, err = subs.UsersWithLapsedCredit(ctx, now, "", 10)
	require.NoError(t, err)
	assert.Empty(t, users)
}

func TestSupportContactOnPostgres(t *testing.T) {
	pool, _ := startLicenseDB(t)
	ctx := t.Context()
	subs := repository.NewPostgresRepository(pool)

	settings, err := subs.Settings(ctx)
	require.NoError(t, err)
	assert.Empty(t, settings.SupportPhone, "nothing is set at first")

	settings.SupportPhone, settings.SupportEmail, settings.SupportZalo = "0900000000", "help@vietgara.vn", "0900000001"
	require.NoError(t, subs.SaveSettings(ctx, settings, ""))

	settings, err = subs.Settings(ctx)
	require.NoError(t, err)
	assert.Equal(t, "0900000000", settings.SupportPhone)
	assert.Equal(t, "help@vietgara.vn", settings.SupportEmail)
	assert.Equal(t, "0900000001", settings.SupportZalo)
}

func TestCashNoteOnPostgres(t *testing.T) {
	pool, admin := startLicenseDB(t)
	ctx := t.Context()
	plans := repository.NewPostgresPlanRepository(pool)
	subs := repository.NewPostgresRepository(pool)

	userID := uuid.NewString()
	_, err := admin.ExecContext(ctx, `INSERT INTO users (id, email, full_name) VALUES ($1, $2, 'Payer')`, userID, userID+"@example.test")
	require.NoError(t, err)

	trial, err := plans.FindByCode(ctx, domain.TrialPlanCode)
	require.NoError(t, err)
	pro, err := plans.FindByCode(ctx, "professional")
	require.NoError(t, err)

	sub := domain.NewTrial(userID, trial, time.Now().UTC())
	_, err = subs.CreateIfAbsent(ctx, sub)
	require.NoError(t, err)

	now, amount := time.Now().UTC(), pro.Price
	req := &domain.PlanPaymentRequest{
		UserID: userID, SubscriptionID: sub.ID, Kind: domain.PaymentChange, PlanID: pro.ID,
		Status: domain.PaymentAwaitingPayment, Reference: domain.NewReference(), QuotedAmount: pro.Price, AmountDue: pro.Price,
		PeriodDays: 365, Instructions: domain.PaymentInstructions{BankName: "VCB"},
	}
	require.NoError(t, subs.CreateRequest(ctx, req))

	req.Status, req.PaymentMethod, req.CashNote = domain.PaymentSubmitted, domain.PaymentCash, "received at the counter"
	req.PayerName, req.TransferredAmount, req.PaidAt, req.SubmittedAt = "Payer", &amount, &now, &now
	require.NoError(t, subs.SaveRequest(ctx, req))

	stored, err := subs.FindRequest(ctx, req.ID)
	require.NoError(t, err)
	assert.Equal(t, "received at the counter", stored.CashNote)
}

// The expiry job pages through lapsed owners by uuid: every owner appears
// once, in uuid order, whatever the database collation.
func TestLapsedCreditPagingOnPostgres(t *testing.T) {
	pool, admin := startLicenseDB(t)
	ctx := t.Context()
	subs := repository.NewPostgresRepository(pool)
	now := time.Now().UTC()

	for i := range 5 {
		id := uuid.NewString()
		_, err := admin.ExecContext(ctx, `INSERT INTO users (id, email, full_name) VALUES ($1, $2, 'Lapsed')`, id, id+"@example.test")
		require.NoError(t, err)
		_, err = admin.ExecContext(ctx, `INSERT INTO credit_ledger (user_id, kind, amount, balance_after, expires_at, remaining)
			VALUES ($1, 'earned', $2, $2, $3, $2)`, id, int64(1000+i), now.Add(-time.Hour))
		require.NoError(t, err)
	}

	// The expected order is the database's own order of the uuid column.
	rows, err := admin.QueryContext(ctx, `SELECT user_id::text FROM credit_ledger ORDER BY user_id`)
	require.NoError(t, err)

	t.Cleanup(func() { _ = rows.Close() })

	var want []string

	for rows.Next() {
		var id string
		require.NoError(t, rows.Scan(&id))

		want = append(want, id)
	}

	require.NoError(t, rows.Err())
	require.Len(t, want, 5)

	var got []string

	after := ""

	for {
		page, err := subs.UsersWithLapsedCredit(ctx, now, after, 2)
		require.NoError(t, err)

		got = append(got, page...)

		if len(page) < 2 {
			break
		}

		after = page[len(page)-1]
	}

	assert.Equal(t, want, got, "each owner once, in uuid order")
}

func TestDeleteRetiredTestPlansOnPostgres(t *testing.T) {
	pool, admin := startLicenseDB(t)
	ctx := t.Context()
	plans := repository.NewPostgresPlanRepository(pool)

	create := func(code string, active bool) *domain.Plan {
		plan := &domain.Plan{
			Code: code, Name: code, Currency: "VND", BillingCycle: domain.BillingCycleYearly,
			MaxGarages: 1, MaxStaff: 1, MaxTransactionsPerDay: 1, CountedKinds: []domain.TransactionKind{domain.TransactionQuote},
			Public: true, Active: active,
		}
		require.NoError(t, plans.Create(ctx, plan))

		return plan
	}

	create("qa-retired", false)
	create("qa-on-sale", true)
	create("other-retired", false)
	used := create("qa-used", false)

	userID := uuid.NewString()
	_, err := admin.ExecContext(ctx, `INSERT INTO users (id, email, full_name) VALUES ($1, 'plan-user@example.com', 'Plan user')`, userID)
	require.NoError(t, err)
	_, err = admin.ExecContext(ctx, `INSERT INTO subscriptions (user_id, plan_id, status, current_period_start, current_period_end)
		VALUES ($1, $2, 'active', now(), now() + interval '1 year')`, userID, used.ID)
	require.NoError(t, err)

	_, err = plans.DeleteRetiredTestPlans(ctx, "")
	require.Error(t, err, "an empty prefix would match every plan")

	deleted, err := plans.DeleteRetiredTestPlans(ctx, "qa-")
	require.NoError(t, err)
	assert.Equal(t, int64(1), deleted, "only the retired, unreferenced test plan")

	for code, want := range map[string]error{
		"qa-retired": domain.ErrPlanNotFound, "qa-on-sale": nil, "other-retired": nil, "qa-used": nil, "starter": nil,
	} {
		_, err := plans.FindByCode(ctx, code)
		if want == nil {
			assert.NoError(t, err, code)
		} else {
			assert.ErrorIs(t, err, want, code)
		}
	}
}
