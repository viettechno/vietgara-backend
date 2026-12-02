package usecase_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/license/domain"
	"github.com/viettechno/vietgara-backend/internal/license/licensetest"
)

var errStockCounts = errors.New("inventory is down")

// noInventory adds a plan sold without the inventory feature and returns its id.
func noInventory(t *testing.T, e *licensetest.Env) string {
	t.Helper()

	plan := &domain.Plan{
		Code: "lite", Name: "Lite", Price: 99000, Currency: "VND", BillingCycle: domain.BillingCycleMonthly,
		MaxGarages: 1, MaxStaff: 5, MaxTransactionsPerDay: 50, ExcludedFeatures: []domain.Feature{domain.FeatureInventory},
		Public: true, Active: true, SortOrder: 5,
	}
	require.NoError(t, e.Store.Plans().Create(t.Context(), plan))

	return plan.ID
}

// change moves user-1 to the plan through an approved payment.
func change(t *testing.T, e *licensetest.Env, planID string, kind domain.PaymentKind) error {
	t.Helper()

	ctx := t.Context()

	v, err := e.Payments.Start(ctx, "user-1", planID, kind)
	require.NoError(t, err)

	_, err = e.Payments.Submit(ctx, "user-1", v.Request.ID, declare(v.Request.AmountDue))
	require.NoError(t, err)

	_, err = e.Payments.Approve(ctx, "admin", v.Request.ID, "ok")

	return err
}

// Moving from a plan without inventory to one with it asks the owner's garages
// to count their stock (Release 12.1); no other plan change does.
func TestApproveRecommendsStockCountWhenInventoryComesBack(t *testing.T) {
	t.Parallel()

	t.Run("a plan with inventory after one without", func(t *testing.T) {
		t.Parallel()

		e := trialOwner(t)
		lite := noInventory(t, e)

		require.NoError(t, change(t, e, lite, domain.PaymentChange))
		assert.Empty(t, e.Store.StockCounts, "leaving inventory is not a recommendation")

		e.Now = e.Now.AddDate(0, 0, 3)

		require.NoError(t, change(t, e, "p-pro", domain.PaymentChange))
		assert.Equal(t, []licensetest.StockCountCall{{Owner: "user-1", Since: e.Now}}, e.Store.StockCounts)
	})

	t.Run("trial to a paid plan with inventory is no transition", func(t *testing.T) {
		t.Parallel()

		e := trialOwner(t)

		require.NoError(t, change(t, e, "p-pro", domain.PaymentChange))
		assert.Empty(t, e.Store.StockCounts)
	})

	t.Run("trial to a plan without inventory is no transition", func(t *testing.T) {
		t.Parallel()

		e := trialOwner(t)
		lite := noInventory(t, e)

		require.NoError(t, change(t, e, lite, domain.PaymentChange))
		assert.Empty(t, e.Store.StockCounts)
	})

	t.Run("a plan with inventory to another one with it", func(t *testing.T) {
		t.Parallel()

		e := trialOwner(t)

		require.NoError(t, change(t, e, "p-pro", domain.PaymentChange))
		require.NoError(t, change(t, e, "p-starter", domain.PaymentChange))
		assert.Empty(t, e.Store.StockCounts, "a plan that excludes only reports keeps inventory")
	})

	t.Run("a renewal of a plan without inventory", func(t *testing.T) {
		t.Parallel()

		e := trialOwner(t)
		lite := noInventory(t, e)

		require.NoError(t, change(t, e, lite, domain.PaymentChange))
		require.NoError(t, change(t, e, lite, domain.PaymentRenew))
		assert.Empty(t, e.Store.StockCounts)
	})

	t.Run("a failed recommendation refuses the approval", func(t *testing.T) {
		t.Parallel()

		e := trialOwner(t)
		lite := noInventory(t, e)

		require.NoError(t, change(t, e, lite, domain.PaymentChange))

		e.Store.Fail["stock-count"] = errStockCounts

		require.Error(t, change(t, e, "p-pro", domain.PaymentChange))
	})
}
