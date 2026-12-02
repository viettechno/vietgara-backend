// Scenario: E2E-LIC-026, E2E-LIC-027, E2E-LIC-028, E2E-LIC-029, E2E-LIC-030
// docs: vietgara-docs/docs/en/05-Testing/E2E_Scenarios/03_License_Subscription.md
package license_test

import (
	"context"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	inventoryv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/inventory/v1"
	licensev1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/license/v1"
	tenantv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/tenant/v1"

	"github.com/viettechno/vietgara-backend/testing/blackbox/client"
	"github.com/viettechno/vietgara-backend/testing/blackbox/fixture"
)

const (
	inventory   = licensev1.Feature_FEATURE_INVENTORY
	receivables = licensev1.Feature_FEATURE_RECEIVABLES
	reports     = licensev1.Feature_FEATURE_REPORTS
	booking     = licensev1.Feature_FEATURE_BOOKING

	// coreCustomers is FEATURE_CUSTOMERS, deprecated: customers are core since
	// Release 12.1 and never accepted as an exclusion.
	coreCustomers = licensev1.Feature(1)
)

// featurePlan creates a plan that excludes the given features, as an admin
// does, and takes it off sale when the test ends.
func featurePlan(t *testing.T, admin *fixture.Actor, label string, excluded ...licensev1.Feature) *licensev1.Plan {
	t.Helper()

	plan, err := admin.API.CreatePlan(t.Context(), &licensev1.Plan{
		Code: fixture.UniquePlanCode(label), Name: "QA " + label, Price: 1_000_000, Currency: "VND",
		BillingCycle: licensev1.BillingCycle_BILLING_CYCLE_YEARLY,
		Limits:       &licensev1.PlanLimits{MaxGarages: 2, MaxStaff: 5, MaxTransactionsPerDay: 50},
		IsPublic:     true, IsActive: true, ExcludedFeatures: excluded,
	})
	require.NoError(t, err)
	fixture.RetirePlanAfterTest(t, admin, plan.GetId())

	return plan
}

// stockedGarage is an owner on the trial, with a garage and 5 litres of oil in
// stock.
func stockedGarage(t *testing.T, label string) (*fixture.Actor, string, string) {
	t.Helper()

	ctx := t.Context()
	owner := fixture.NewVerifiedOwner(t, label)

	garage, err := owner.API.CreateGarage(ctx, &tenantv1.Garage{Name: "Features " + label})
	require.NoError(t, err)

	unit := fixture.NewUnit(t, owner.API, garage.GetId(), "Litre", "L")
	part := fixture.NewPart(t, owner.API, garage.GetId(), "FT-"+strconv.FormatInt(time.Now().UnixNano()%1_000_000, 10), "Oil", unit)

	_, err = owner.API.ReceiveStock(ctx, garage.GetId(), part.GetId(), "5", "", 80_000)
	require.NoError(t, err)

	return owner, garage.GetId(), part.GetId()
}

func requireNotInPlan(t *testing.T, err error) {
	t.Helper()

	fixture.RequireAPIError(t, err, http.StatusPaymentRequired, "FEATURE_NOT_IN_PLAN")
	assert.Contains(t, client.AsAPIError(err).Message, "not included in your plan")
}

// Scenario: E2E-LIC-026: a plan created without exclusions includes every
// feature of the catalogue; the admin excludes one and it is saved as
// excluded. The list of included features is output only, and a core feature
// cannot be excluded.
func TestNewPlanIncludesEveryFeatureUntilTheAdminExcludesOne(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	admin := fixture.PlatformAdmin(t)

	catalogue, err := admin.API.ListFeatureCatalogue(ctx)
	require.NoError(t, err)
	assert.Equal(t, []licensev1.Feature{inventory, receivables, reports, booking}, catalogue, "every excludable feature, in display order")

	plan := featurePlan(t, admin, "lic026")
	assert.Empty(t, plan.GetExcludedFeatures())
	assert.Equal(t, catalogue, plan.GetFeatures(), "all ticked by default")

	updated, err := admin.API.UpdatePlan(ctx, plan.GetId(), &licensev1.Plan{ExcludedFeatures: []licensev1.Feature{reports}}, "excluded_features")
	require.NoError(t, err, "nobody uses the plan yet")
	assert.Equal(t, []licensev1.Feature{reports}, updated.GetExcludedFeatures())
	assert.Equal(t, []licensev1.Feature{inventory, receivables, booking}, updated.GetFeatures())

	// A change that leaves the exclusions out of the mask leaves them alone.
	renamed, err := admin.API.UpdatePlan(ctx, plan.GetId(), &licensev1.Plan{Description: "renamed"}, "description")
	require.NoError(t, err)
	assert.Equal(t, []licensev1.Feature{reports}, renamed.GetExcludedFeatures())

	// The included list is output only: an old client that sends it is refused.
	_, err = admin.API.UpdatePlan(ctx, plan.GetId(), &licensev1.Plan{Features: []licensev1.Feature{inventory}}, "features")
	fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "VALIDATION_ERROR")
	assert.Contains(t, client.AsAPIError(err).Message, "excludedFeatures")

	_, err = admin.API.CreatePlan(ctx, &licensev1.Plan{
		Code: fixture.UniquePlanCode("lic026-old"), Name: "Old client", Currency: "VND",
		BillingCycle: licensev1.BillingCycle_BILLING_CYCLE_YEARLY, Limits: &licensev1.PlanLimits{MaxGarages: 1, MaxStaff: 1, MaxTransactionsPerDay: 1},
		Features: []licensev1.Feature{inventory, receivables, reports},
	})
	fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "VALIDATION_ERROR")

	for name, feature := range map[string]licensev1.Feature{"core": coreCustomers, "unspecified": 0} {
		_, err = admin.API.UpdatePlan(ctx, plan.GetId(), &licensev1.Plan{ExcludedFeatures: []licensev1.Feature{feature}}, "excluded_features")
		fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "VALIDATION_ERROR")
		assert.Contains(t, client.AsAPIError(err).Message, "excludedFeatures", name)
	}

	// The refused writes changed nothing.
	again, err := admin.API.UpdatePlan(ctx, plan.GetId(), &licensev1.Plan{Description: "again"}, "description")
	require.NoError(t, err)
	assert.Equal(t, []licensev1.Feature{reports}, again.GetExcludedFeatures())
}

// Scenario: E2E-LIC-027, E2E-LIC-028: a garage on a plan without inventory is
// refused the inventory API, reads and writes, with 402 FEATURE_NOT_IN_PLAN
// while its core work goes on; the owner's data is kept, and back on a plan
// that includes inventory it is readable again, unchanged, and the garage is
// recommended to count its stock until a stock count is completed.
func TestGarageOnAPlanWithoutInventory(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	admin := fixture.PlatformAdmin(t)
	owner, garageID, partID := stockedGarage(t, "lic027")

	// On the trial, which includes everything, nothing is recommended.
	advice, err := owner.API.GetStockCountRecommendation(ctx, garageID)
	require.NoError(t, err)
	assert.False(t, advice.GetRecommended())
	assert.Nil(t, advice.GetSince())

	without := featurePlan(t, admin, "lic027-no-inv", inventory)
	fixture.SwitchPlanByID(t, owner, without.GetId(), without.GetName())

	_, err = owner.API.GetStockCountRecommendation(ctx, garageID)
	requireNotInPlan(t, err)

	entitlements, err := owner.API.GetGarageEntitlements(ctx, garageID)
	require.NoError(t, err, "the entitlements stay readable")
	assert.Equal(t, []licensev1.Feature{receivables, reports, booking}, entitlements.GetFeatures(), "only the included features")

	_, err = owner.API.ListStockLevels(ctx, garageID)
	requireNotInPlan(t, err)

	_, err = owner.API.GetStockLevel(ctx, garageID, partID)
	requireNotInPlan(t, err)

	_, err = owner.API.CreateGoodsReceipt(ctx, garageID, &inventoryv1.GoodsReceipt{
		Lines: []*inventoryv1.GoodsReceiptLine{{PartId: partID, EnteredQuantity: "1", UnitCost: new(int64(1))}},
	})
	requireNotInPlan(t, err)

	// Core work is not affected: customers, repair orders and the catalogue.
	_, err = owner.API.ListCustomers(ctx, garageID)
	require.NoError(t, err)

	_, err = owner.API.ListRepairOrders(ctx, garageID)
	require.NoError(t, err)

	// A plan that includes inventory brings the data back as it was.
	before := time.Now().Add(-time.Minute)
	with := featurePlan(t, admin, "lic028-inv", reports)
	fixture.SwitchPlanByID(t, owner, with.GetId(), with.GetName())

	entitlements, err = owner.API.GetGarageEntitlements(ctx, garageID)
	require.NoError(t, err)
	assert.Equal(t, []licensev1.Feature{inventory, receivables, booking}, entitlements.GetFeatures())

	level, err := owner.API.GetStockLevel(ctx, garageID, partID)
	require.NoError(t, err)
	assert.Equal(t, "5", level.GetQuantityOnHand(), "the stock is kept while the feature is excluded")

	_, err = owner.API.GetRevenueReport(ctx, garageID, 0, "", "")
	requireNotInPlan(t, err)

	// Stock changes were not recorded in between: the garage is recommended
	// to count its stock, from the moment the plan came back.
	advice, err = owner.API.GetStockCountRecommendation(ctx, garageID)
	require.NoError(t, err)
	assert.True(t, advice.GetRecommended())
	require.NotNil(t, advice.GetSince())
	assert.True(t, advice.GetSince().AsTime().After(before), "since is when the plan came back")

	// Completing a stock count ends it.
	count, err := owner.API.CreateStockCount(ctx, garageID, &inventoryv1.StockCount{Name: "After the plan change"})
	require.NoError(t, err)

	count, err = owner.API.AddStockCountLines(ctx, garageID, count.GetId(), []string{partID}, "")
	require.NoError(t, err)
	require.Len(t, count.GetLines(), 1)

	_, err = owner.API.CountStockLine(ctx, garageID, count.GetId(), count.GetLines()[0].GetId(), "", "4")
	require.NoError(t, err)

	advice, err = owner.API.GetStockCountRecommendation(ctx, garageID)
	require.NoError(t, err)
	assert.True(t, advice.GetRecommended(), "a draft count does not end it")

	_, err = owner.API.CompleteStockCount(ctx, garageID, count.GetId(), false)
	require.NoError(t, err)

	advice, err = owner.API.GetStockCountRecommendation(ctx, garageID)
	require.NoError(t, err)
	assert.False(t, advice.GetRecommended())
	assert.Nil(t, advice.GetSince())
}

// Scenario: E2E-LIC-029: the exclusions of a plan with subscribers are locked
// like its price and limits, and the trial plan cannot exclude anything.
func TestExclusionsAreLockedAndTheTrialIncludesEverything(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	admin := fixture.PlatformAdmin(t)

	plan := featurePlan(t, admin, "lic029")
	subscriber := fixture.NewVerifiedOwner(t, "lic029-sub")
	fixture.SwitchPlanByID(t, subscriber, plan.GetId(), plan.GetName())

	_, err := admin.API.UpdatePlan(ctx, plan.GetId(), &licensev1.Plan{ExcludedFeatures: []licensev1.Feature{reports}}, "excluded_features")
	fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "PLAN_HAS_SUBSCRIBERS")

	// Sending the same exclusions back (none) is not a change.
	same, err := admin.API.UpdatePlan(ctx, plan.GetId(), &licensev1.Plan{Description: "same"}, "excluded_features", "description")
	require.NoError(t, err)
	assert.Empty(t, same.GetExcludedFeatures())

	plans, err := admin.API.ListAllPlans(ctx)
	require.NoError(t, err)

	var trial *licensev1.Plan

	for _, p := range plans {
		if p.GetCode() == "trial" {
			trial = p
		}
	}

	require.NotNil(t, trial)
	assert.Empty(t, trial.GetExcludedFeatures())

	_, err = admin.API.UpdatePlan(ctx, trial.GetId(), &licensev1.Plan{ExcludedFeatures: []licensev1.Feature{inventory}}, "excluded_features")
	fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "VALIDATION_ERROR")
	assert.Contains(t, client.AsAPIError(err).Message, "excludedFeatures")

	// The refusal changed nothing: new owners still start with every feature.
	owner := fixture.NewVerifiedOwner(t, "lic029-trial")

	garage, err := owner.API.CreateGarage(ctx, &tenantv1.Garage{Name: "Trial features"})
	require.NoError(t, err)

	entitlements, err := owner.API.GetGarageEntitlements(ctx, garage.GetId())
	require.NoError(t, err)
	assert.Equal(t, []licensev1.Feature{inventory, receivables, reports, booking}, entitlements.GetFeatures())
}

// Scenario: E2E-LIC-030: a support session sees what the owner sees, including
// the data of a feature the plan excludes, and stays read-only: the feature
// check does not apply to it, a write is refused as SUPPORT_READ_ONLY. The
// owner's entitlements list only the included features.
func TestSupportSessionReadsAnExcludedFeature(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	admin := fixture.PlatformAdmin(t)
	owner, garageID, partID := stockedGarage(t, "lic030")

	plan := featurePlan(t, admin, "lic030", inventory)
	fixture.SwitchPlanByID(t, owner, plan.GetId(), plan.GetName())

	_, err := owner.API.ListStockLevels(ctx, garageID)
	requireNotInPlan(t, err)

	entitlements, err := owner.API.GetGarageEntitlements(ctx, garageID)
	require.NoError(t, err)
	assert.NotContains(t, entitlements.GetFeatures(), inventory)

	grant, err := admin.API.RequestSupportGrant(ctx, garageID, "plan feature check", 1)
	require.NoError(t, err)

	t.Cleanup(func() {
		_, _ = admin.API.EndSupportGrant(context.WithoutCancel(ctx), grant.GetId())
	})

	level, err := admin.API.GetStockLevel(ctx, garageID, partID)
	require.NoError(t, err, "support reads the data of the excluded feature")
	assert.Equal(t, "5", level.GetQuantityOnHand())

	_, err = admin.API.CreateGoodsReceipt(ctx, garageID, &inventoryv1.GoodsReceipt{
		Lines: []*inventoryv1.GoodsReceiptLine{{PartId: partID, EnteredQuantity: "1", UnitCost: new(int64(1))}},
	})
	fixture.RequireAPIError(t, err, http.StatusForbidden, "SUPPORT_READ_ONLY")
}
