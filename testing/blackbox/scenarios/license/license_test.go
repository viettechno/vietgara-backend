// Package license_test covers License & Subscription at API level: the
// trial an owner gets with their first garage, switching to a paid plan, a refused downgrade
// while usage exceeds the new plan, staff-limit counting, and the garage
// entitlements read. Plan banners, the admin web and time-driven
// read-only/suspended transitions are web-E2E or need a platform admin
// and time control the API suite does not have.
package license_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	licensev1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/license/v1"
	tenantv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/tenant/v1"

	"github.com/viettechno/vietgara-backend/testing/blackbox/client"
	"github.com/viettechno/vietgara-backend/testing/blackbox/fixture"
)

// planIDByName returns the id of the plan with the given name.
func planIDByName(t *testing.T, api *client.Client, name string) string {
	t.Helper()

	plans, err := api.ListPlans(t.Context())
	require.NoError(t, err)

	for _, p := range plans {
		if p.GetName() == name {
			return p.GetId()
		}
	}

	t.Fatalf("no %q plan among the listed plans", name)

	return ""
}

// Scenario: E2E-LIC-001, E2E-LIC-034 (partial): a verified owner who owns no
// garage has no subscription and no trial (pre-14.1 decision, FR-LIC-01):
// reading it answers 404 SUBSCRIPTION_NOT_FOUND and a plan cannot be requested;
// the no-plan message of the page is web-E2E.
func TestNoTrialBeforeTheFirstGarage(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	owner := fixture.NewVerifiedOwner(t, "lic-no-trial")

	_, err := owner.API.MySubscription(ctx)
	fixture.RequireAPIError(t, err, http.StatusNotFound, "SUBSCRIPTION_NOT_FOUND")

	// Reading again does not start one either.
	_, err = owner.API.MySubscription(ctx)
	fixture.RequireAPIError(t, err, http.StatusNotFound, "SUBSCRIPTION_NOT_FOUND")

	list, err := owner.API.ListPlansResponse(ctx)
	require.NoError(t, err)

	// The no-plan message shows the trial length, though the trial plan is not offered.
	assert.Positive(t, list.GetTrialDays())

	var names []string

	for _, p := range list.GetData() {
		names = append(names, p.GetName())
		assert.NotEqual(t, "trial", p.GetCode(), "the trial plan is not offered")
	}

	assert.Contains(t, names, "Starter")
	assert.Contains(t, names, "Pro")

	_, err = owner.API.CreatePlanPaymentRequest(ctx, planIDByName(t, owner.API, "Starter"),
		licensev1.PlanPaymentKind_PLAN_PAYMENT_KIND_CHANGE)
	fixture.RequireAPIError(t, err, http.StatusNotFound, "SUBSCRIPTION_NOT_FOUND")
}

// Scenario: E2E-LIC-001, E2E-LIC-032 (partial): the trial starts with the owner's first
// garage, with the trial limits, and a second garage (after the first one is
// switched off, so the plan limit is not what is tested) gives no second
// trial; the banner and plan cards are web-E2E.
func TestTrialStartsWithTheFirstGarage(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	owner := fixture.NewVerifiedOwner(t, "lic-trial")

	first := fixture.StartTrial(t, owner)

	sub, err := owner.API.MySubscription(ctx)
	require.NoError(t, err)
	assert.Equal(t, licensev1.SubscriptionStatus_SUBSCRIPTION_STATUS_TRIAL, sub.GetStatus())
	assert.Equal(t, "trial", sub.GetPlan().GetCode())
	assert.EqualValues(t, 1, sub.GetUsage().GetGarages())
	assert.EqualValues(t, 0, sub.GetUsage().GetStaff())
	assert.EqualValues(t, 0, sub.GetUsage().GetTransactionsToday())
	assert.NotNil(t, sub.GetTrialEndAt())

	// The trial plan allows one garage.
	_, err = owner.API.CreateGarage(ctx, &tenantv1.Garage{Name: "Blackbox Second"})
	fixture.RequireAPIError(t, err, http.StatusPaymentRequired, "PLAN_LIMIT_REACHED")

	// The first garage is switched off and another created: the trial of the
	// account is the same one, not a new one.
	_, err = owner.API.UpdateGarage(ctx, first.GetId(),
		&tenantv1.Garage{Status: tenantv1.GarageStatus_GARAGE_STATUS_INACTIVE}, "status")
	require.NoError(t, err)

	_, err = owner.API.CreateGarage(ctx, &tenantv1.Garage{Name: "Blackbox Replacement"})
	require.NoError(t, err)

	again, err := owner.API.MySubscription(ctx)
	require.NoError(t, err)
	assert.Equal(t, sub.GetId(), again.GetId(), "the same subscription")
	assert.Equal(t, "trial", again.GetPlan().GetCode())
	assert.True(t, sub.GetTrialEndAt().AsTime().Equal(again.GetTrialEndAt().AsTime()), "the trial did not restart")
	assert.EqualValues(t, 1, again.GetUsage().GetGarages())
}

// Scenario: E2E-LIC-033 (partial): any member of a garage reads the garage's
// plan with the entitlements (plan, status, period end, limits, the owner's
// usage and features) with no permission beyond membership; only the owner can
// change it; somebody outside the garage and an anonymous caller cannot read
// it. Payment details are not part of the view.
func TestStaffReadsTheGaragePlan(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	owner, garage := fixture.NewTrialOwner(t, "lic-plan-view")

	groups, err := owner.API.ListStaffGroups(ctx, garage.GetId())
	require.NoError(t, err)
	require.NotEmpty(t, groups)

	member := fixture.NewVerifiedOwner(t, "lic-plan-member")

	cand, err := owner.API.LookupStaffCandidate(ctx, garage.GetId(), member.Email)
	require.NoError(t, err)

	_, err = owner.API.CreateInvitation(ctx, garage.GetId(), cand.GetUserId(), []string{groups[0].GetId()})
	require.NoError(t, err)

	invitations, err := member.API.ListMyInvitations(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, invitations)

	_, err = member.API.AcceptInvitation(ctx, invitations[0].GetId())
	require.NoError(t, err)

	view, err := member.API.GetGarageEntitlements(ctx, garage.GetId())
	require.NoError(t, err)
	assert.Equal(t, garage.GetId(), view.GetGarageId())
	assert.Equal(t, "trial", view.GetPlanCode())
	assert.NotEmpty(t, view.GetPlanName())
	assert.Equal(t, licensev1.SubscriptionStatus_SUBSCRIPTION_STATUS_TRIAL, view.GetStatus())
	assert.NotNil(t, view.GetTrialEndAt())
	assert.NotNil(t, view.GetCurrentPeriodEnd())
	assert.False(t, view.GetReadOnly())
	assert.EqualValues(t, 1, view.GetLimits().GetMaxGarages())
	assert.Positive(t, view.GetLimits().GetMaxStaff())
	assert.Positive(t, view.GetLimits().GetMaxTransactionsPerDay())
	assert.EqualValues(t, 1, view.GetUsage().GetGarages())
	assert.EqualValues(t, 1, view.GetUsage().GetStaff(), "the usage is the owner's, across the garage's staff")
	assert.NotEmpty(t, view.GetFeatures())
	assert.False(t, view.GetCanChangePlan(), "only the owner changes the plan")

	// The owner reads the same view and may change the plan.
	ownerView, err := owner.API.GetGarageEntitlements(ctx, garage.GetId())
	require.NoError(t, err)
	assert.Equal(t, view.GetPlanCode(), ownerView.GetPlanCode())
	assert.True(t, ownerView.GetCanChangePlan())

	// Not a member of the garage, and not signed in.
	outsider := fixture.NewVerifiedOwner(t, "lic-plan-outsider")

	_, err = outsider.API.GetGarageEntitlements(ctx, garage.GetId())
	fixture.RequireAPIError(t, err, http.StatusForbidden, "")

	_, err = fixture.Anonymous(t).GetGarageEntitlements(ctx, garage.GetId())
	fixture.RequireAPIError(t, err, http.StatusUnauthorized, "")
}

// Scenario: E2E-LIC-001 (partial): the garage entitlements read reflects
// the owner's trial — asserted at API level; the UI lock is web-E2E.
func TestGarageEntitlementsTrial(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	owner := fixture.NewVerifiedOwner(t, "lic-entitle")

	garage, err := owner.API.CreateGarage(ctx, &tenantv1.Garage{Name: "Blackbox Entitlements"})
	require.NoError(t, err)

	ent, err := owner.API.GetGarageEntitlements(ctx, garage.GetId())
	require.NoError(t, err)
	assert.Equal(t, "trial", ent.GetPlanCode())
	assert.Equal(t, licensev1.SubscriptionStatus_SUBSCRIPTION_STATUS_TRIAL, ent.GetStatus())
	assert.False(t, ent.GetReadOnly())

	_, err = fixture.Anonymous(t).GetGarageEntitlements(ctx, garage.GetId())
	fixture.RequireAPIError(t, err, http.StatusUnauthorized, "")
}

// Scenario: E2E-LIC-002 (partial): the owner switches from the trial to
// a paid plan through the bank-transfer flow — the API substance (plan,
// active status) is asserted; the dialog copy and the admin list are
// web-E2E.
func TestSwitchToPaidPlan(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	owner := fixture.NewVerifiedOwner(t, "lic-switch")

	sub := fixture.SwitchPlan(t, owner, "Starter")
	assert.Equal(t, licensev1.SubscriptionStatus_SUBSCRIPTION_STATUS_ACTIVE, sub.GetStatus())
	assert.Equal(t, "starter", sub.GetPlan().GetCode())
	assert.NotNil(t, sub.GetCurrentPeriodEnd())

	again, err := owner.API.MySubscription(ctx)
	require.NoError(t, err)
	assert.Equal(t, "starter", again.GetPlan().GetCode())
	assert.Equal(t, licensev1.SubscriptionStatus_SUBSCRIPTION_STATUS_ACTIVE, again.GetStatus())
}

// Scenario: E2E-LIC-002 (partial): paying for an unknown or unavailable
// plan is refused — the API guard behind the plan cards.
func TestChangeToUnknownPlanRefused(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	owner, _ := fixture.NewTrialOwner(t, "lic-badplan")

	_, err := owner.API.CreatePlanPaymentRequest(ctx, "00000000-0000-4000-8000-000000000099",
		licensev1.PlanPaymentKind_PLAN_PAYMENT_KIND_CHANGE)
	fixture.RequireAPIError(t, err, http.StatusNotFound, "")
}

// Scenario: E2E-LIC-003 (partial): a downgrade is refused while usage
// exceeds the new plan — asserted at API level with two active garages
// on Pro and a refused switch to Starter (402 PLAN_LIMIT_REACHED); the
// settings-screen flow is web-E2E.
func TestDowngradeRefusedOverLimit(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	owner, _ := fixture.NewTrialOwner(t, "lic-downgrade")

	fixture.SwitchPlan(t, owner, "Pro")

	_, err := owner.API.CreateGarage(ctx, &tenantv1.Garage{Name: "Blackbox Downgrade A"})
	require.NoError(t, err)

	_, err = owner.API.CreatePlanPaymentRequest(ctx, planIDByName(t, owner.API, "Starter"),
		licensev1.PlanPaymentKind_PLAN_PAYMENT_KIND_CHANGE)
	fixture.RequireAPIError(t, err, http.StatusPaymentRequired, "PLAN_LIMIT_REACHED")

	sub, err := owner.API.MySubscription(ctx)
	require.NoError(t, err)
	assert.Equal(t, "professional", sub.GetPlan().GetCode())
	assert.EqualValues(t, 2, sub.GetUsage().GetGarages())
}

// Scenario: E2E-LIC-004 (partial): the staff limit counts members and
// pending invitations once per person, never the owner — asserted at API
// level through usage; the Staff page badge and the refused-invite dialog
// are web-E2E.
func TestStaffLimitCounting(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	owner := fixture.NewVerifiedOwner(t, "lic-staff")

	garage, err := owner.API.CreateGarage(ctx, &tenantv1.Garage{Name: "Blackbox Staff Count"})
	require.NoError(t, err)

	groups, err := owner.API.ListStaffGroups(ctx, garage.GetId())
	require.NoError(t, err)
	require.NotEmpty(t, groups)

	member := fixture.NewVerifiedOwner(t, "lic-member")

	cand, err := owner.API.LookupStaffCandidate(ctx, garage.GetId(), member.Email)
	require.NoError(t, err)

	_, err = owner.API.CreateInvitation(ctx, garage.GetId(), cand.GetUserId(), []string{groups[0].GetId()})
	require.NoError(t, err)

	pending := fixture.NewVerifiedOwner(t, "lic-pending")

	pendingCand, err := owner.API.LookupStaffCandidate(ctx, garage.GetId(), pending.Email)
	require.NoError(t, err)

	_, err = owner.API.CreateInvitation(ctx, garage.GetId(), pendingCand.GetUserId(), []string{groups[0].GetId()})
	require.NoError(t, err)

	mine, err := member.API.ListMyInvitations(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, mine)

	_, err = member.API.AcceptInvitation(ctx, mine[0].GetId())
	require.NoError(t, err)

	sub, err := owner.API.MySubscription(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 2, sub.GetUsage().GetStaff(), "one member plus one pending invitation, owner never counted")
}
