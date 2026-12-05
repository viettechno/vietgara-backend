package handler_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	licensev1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/license/v1"

	"github.com/viettechno/vietgara-backend/internal/license/handler"
	"github.com/viettechno/vietgara-backend/internal/license/licensetest"
	"github.com/viettechno/vietgara-backend/internal/middleware"
	"github.com/viettechno/vietgara-backend/internal/platform/access"
	"github.com/viettechno/vietgara-backend/internal/platform/auth"
)

func reason(err error) string {
	for _, d := range status.Convert(err).Details() {
		if info, ok := d.(*errdetails.ErrorInfo); ok {
			return info.GetReason()
		}
	}

	return ""
}

func as(t *testing.T, userID string) context.Context {
	t.Helper()

	claims := &auth.Claims{}
	claims.Subject = userID

	return middleware.WithClaims(t.Context(), claims)
}

func newServer() (*handler.Server, *licensetest.Env) {
	e := licensetest.NewEnv()

	return handler.NewServer(e.Subscriptions, e.Entitlements, e.Payments), e
}

func TestPoliciesAndWiring(t *testing.T) {
	t.Parallel()

	p := handler.Policies()
	assert.Len(t, p, 23)
	assert.Equal(t, access.PlatformPlanWrite, p[licensev1.LicenseAdminService_CreatePlan_FullMethodName].Platform)
	assert.True(t, p[licensev1.LicenseService_GetGarageEntitlements_FullMethodName].SkipLicense)
	assert.True(t, p[licensev1.LicenseService_ListPlans_FullMethodName].AllowUnverified)

	_, e := newServer()
	e.Store.Owners["g-1"] = "owner"
	l, err := handler.NewEnforcement(e.Entitlements).License(t.Context(), "g-1")
	require.NoError(t, err)
	assert.Equal(t, middleware.License{}, l)
}

func TestLicenseService(t *testing.T) {
	t.Parallel()

	srv, e := newServer()
	ctx := as(t, "owner")
	e.Store.Owners["g-1"] = "owner"

	plans, err := srv.ListPlans(ctx, &licensev1.ListPlansRequest{})
	require.NoError(t, err)
	require.Len(t, plans.GetData(), 2)
	assert.Equal(t, licensev1.BillingCycle_BILLING_CYCLE_YEARLY, plans.GetData()[1].GetBillingCycle())
	assert.EqualValues(t, 20, plans.GetData()[1].GetLimits().GetMaxStaff())
	assert.Equal(t, []licensev1.Feature{
		licensev1.Feature_FEATURE_INVENTORY, licensev1.Feature_FEATURE_RECEIVABLES, licensev1.Feature_FEATURE_REPORTS,
		licensev1.Feature_FEATURE_BOOKING,
	}, plans.GetFeatureCatalogue(), "the catalogue of excludable features, in display order")
	assert.EqualValues(t, 60, plans.GetTrialDays(), "the trial plan's length, though the trial plan is not listed")
	assert.Equal(t, []licensev1.Feature{licensev1.Feature_FEATURE_REPORTS}, plans.GetData()[0].GetExcludedFeatures())
	assert.Equal(t, []licensev1.Feature{
		licensev1.Feature_FEATURE_INVENTORY, licensev1.Feature_FEATURE_RECEIVABLES, licensev1.Feature_FEATURE_BOOKING,
	}, plans.GetData()[0].GetFeatures())

	// No subscription until the owner's first garage starts the trial.
	_, err = srv.GetMySubscription(ctx, &licensev1.GetMySubscriptionRequest{})
	assert.Equal(t, "SUBSCRIPTION_NOT_FOUND", reason(err))
	assert.Equal(t, codes.NotFound, status.Code(err))

	require.NoError(t, e.StartTrial(ctx, "owner"))

	sub, err := srv.GetMySubscription(ctx, &licensev1.GetMySubscriptionRequest{})
	require.NoError(t, err)
	assert.Equal(t, licensev1.SubscriptionStatus_SUBSCRIPTION_STATUS_TRIAL, sub.GetSubscription().GetStatus())
	assert.NotNil(t, sub.GetSubscription().GetTrialEndAt())
	assert.NotNil(t, sub.GetSubscription().GetUsage())
	assert.Len(t, sub.GetSubscription().GetPlan().GetFeatures(), 4, "the subscription's plan lists its included features")
	assert.Empty(t, sub.GetSubscription().GetPlan().GetExcludedFeatures())

	created, err := srv.CreatePlanPaymentRequest(ctx, &licensev1.CreatePlanPaymentRequestRequest{
		PlanId: "p-pro", Kind: licensev1.PlanPaymentKind_PLAN_PAYMENT_KIND_CHANGE,
	})
	require.NoError(t, err)
	assert.EqualValues(t, 599000, created.GetRequest().GetAmountDue())
	assert.Equal(t, licensev1.PlanPaymentStatus_PLAN_PAYMENT_STATUS_AWAITING_PAYMENT, created.GetRequest().GetStatus())

	_, err = srv.CreatePlanPaymentRequest(ctx, &licensev1.CreatePlanPaymentRequestRequest{PlanId: "p-legacy"})
	require.Error(t, err)

	mine, err := srv.ListMyPlanPaymentRequests(ctx, &licensev1.ListMyPlanPaymentRequestsRequest{})
	require.NoError(t, err)
	require.Len(t, mine.GetData(), 1)

	_, err = srv.SubmitPlanPayment(ctx, &licensev1.SubmitPlanPaymentRequest{
		RequestId: created.GetRequest().GetId(), PayerName: "A", TransferredAmount: 599000,
		Evidence: &licensev1.PaymentEvidence{Content: []byte("png"), ContentType: "image/png"},
	})
	require.NoError(t, err)

	queue, err := srv.ListPlanPaymentRequests(as(t, "admin"), &licensev1.ListPlanPaymentRequestsRequest{
		Status: licensev1.PlanPaymentStatus_PLAN_PAYMENT_STATUS_SUBMITTED,
	})
	require.NoError(t, err)
	require.Len(t, queue.GetData(), 1)

	approved, err := srv.ApprovePlanPayment(as(t, "admin"), &licensev1.ApprovePlanPaymentRequest{RequestId: created.GetRequest().GetId()})
	require.NoError(t, err)
	assert.Equal(t, "pro", approved.GetSubscription().GetPlan().GetCode())

	instructions, err := srv.GetPaymentInstructions(ctx, &licensev1.GetPaymentInstructionsRequest{})
	require.NoError(t, err)
	assert.NotNil(t, instructions.GetInstructions())

	settings, err := srv.UpdatePlatformPaymentSettings(as(t, "admin"), &licensev1.UpdatePlatformPaymentSettingsRequest{
		Settings:   &licensev1.PlatformPaymentSettings{BankName: "VCB"},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"bank_name"}},
	})
	require.NoError(t, err)
	assert.Equal(t, "VCB", settings.GetSettings().GetBankName())

	_, err = srv.UpdatePlatformPaymentSettings(as(t, "admin"), &licensev1.UpdatePlatformPaymentSettingsRequest{
		Settings: &licensev1.PlatformPaymentSettings{}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"qr_url"}},
	})
	require.Error(t, err)

	ent, err := srv.GetGarageEntitlements(ctx, &licensev1.GetGarageEntitlementsRequest{GarageId: "g-1"})
	require.NoError(t, err)
	assert.Equal(t, "g-1", ent.GetEntitlements().GetGarageId())
	assert.False(t, ent.GetEntitlements().GetReadOnly())
	assert.Len(t, ent.GetEntitlements().GetFeatures(), 4, "the trial includes every feature")

	_, err = srv.GetGarageEntitlements(ctx, &licensev1.GetGarageEntitlementsRequest{GarageId: "unknown"})
	assert.Equal(t, "NOT_FOUND", reason(err))

	e.Store.Fail["plans.code"] = assert.AnError
	_, err = srv.ListPlans(ctx, &licensev1.ListPlansRequest{})
	require.Error(t, err, "the trial length cannot be read")
	delete(e.Store.Fail, "plans.code")

	e.Store.Fail["plans.list"] = assert.AnError
	_, err = srv.ListPlans(ctx, &licensev1.ListPlansRequest{})
	require.Error(t, err)
	_, err = srv.ListAllPlans(ctx, &licensev1.ListAllPlansRequest{})
	require.Error(t, err)

	e.Store.Fail["subs.find"] = assert.AnError
	_, err = srv.GetMySubscription(ctx, &licensev1.GetMySubscriptionRequest{})
	require.Error(t, err)
}

func TestGarageEntitlementsShowThePlan(t *testing.T) {
	t.Parallel()

	srv, e := newServer()
	ctx := as(t, "owner")
	e.Store.Owners["g-1"] = "owner"

	// No subscription until the owner's first garage starts the trial.
	_, err := srv.GetGarageEntitlements(ctx, &licensev1.GetGarageEntitlementsRequest{GarageId: "g-1"})
	assert.Equal(t, "SUBSCRIPTION_NOT_FOUND", reason(err))
	assert.Equal(t, codes.NotFound, status.Code(err))

	require.NoError(t, e.StartTrial(ctx, "owner"))
	e.Store.Garages["owner"], e.Store.Staff["owner"] = 1, 3

	// A member (not the owner) sees the plan and cannot change it.
	member := access.WithAccess(ctx, &access.Access{GarageID: "g-1", UserID: "member", OwnerUserID: "owner"})

	got, err := srv.GetGarageEntitlements(member, &licensev1.GetGarageEntitlementsRequest{GarageId: "g-1"})
	require.NoError(t, err)

	view := got.GetEntitlements()
	assert.Equal(t, "g-1", view.GetGarageId())
	assert.Equal(t, "trial", view.GetPlanCode())
	assert.Equal(t, "Trial", view.GetPlanName())
	assert.Equal(t, licensev1.SubscriptionStatus_SUBSCRIPTION_STATUS_TRIAL, view.GetStatus())
	assert.NotNil(t, view.GetTrialEndAt())
	assert.NotNil(t, view.GetCurrentPeriodEnd())
	assert.EqualValues(t, 5, view.GetLimits().GetMaxStaff())
	assert.EqualValues(t, 3, view.GetUsage().GetStaff())
	assert.EqualValues(t, 1, view.GetUsage().GetGarages())
	assert.Len(t, view.GetFeatures(), 4)
	assert.False(t, view.GetReadOnly())
	assert.False(t, view.GetCanChangePlan())

	// The owner may change it.
	owner := access.WithAccess(ctx, &access.Access{GarageID: "g-1", UserID: "owner", OwnerUserID: "owner", Owner: true})

	got, err = srv.GetGarageEntitlements(owner, &licensev1.GetGarageEntitlementsRequest{GarageId: "g-1"})
	require.NoError(t, err)
	assert.True(t, got.GetEntitlements().GetCanChangePlan())
}

// The included list is output only: an old client that sends it without a mask
// is refused, so it cannot reset exclusions it does not know; a plan sent back
// as fetched with a mask that leaves it out is an ordinary edit.
func TestPlanFeaturesFieldIsOutputOnly(t *testing.T) {
	t.Parallel()

	srv, _ := newServer()
	ctx := as(t, "admin")

	created, err := srv.CreatePlan(ctx, &licensev1.CreatePlanRequest{Plan: &licensev1.Plan{
		Code: "outonly", Name: "Out only", Currency: "VND", BillingCycle: licensev1.BillingCycle_BILLING_CYCLE_YEARLY,
		Limits:           &licensev1.PlanLimits{MaxGarages: 1, MaxStaff: 1, MaxTransactionsPerDay: 1},
		ExcludedFeatures: []licensev1.Feature{licensev1.Feature_FEATURE_REPORTS},
	}})
	require.NoError(t, err)

	planID := created.GetPlan().GetId()

	fetched, err := srv.UpdatePlan(ctx, &licensev1.UpdatePlanRequest{
		PlanId: planID, Plan: &licensev1.Plan{Name: "Fetched", Features: []licensev1.Feature{licensev1.Feature_FEATURE_INVENTORY}},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"name"}},
	})
	require.NoError(t, err)
	assert.Equal(t, "Fetched", fetched.GetPlan().GetName())

	_, err = srv.UpdatePlan(ctx, &licensev1.UpdatePlanRequest{PlanId: planID, Plan: &licensev1.Plan{Features: []licensev1.Feature{licensev1.Feature_FEATURE_INVENTORY}}})
	assert.Equal(t, "VALIDATION_ERROR", reason(err))
	assert.Contains(t, status.Convert(err).Message(), "excludedFeatures")

	again, err := srv.UpdatePlan(ctx, &licensev1.UpdatePlanRequest{
		PlanId: planID, Plan: &licensev1.Plan{Description: "x"}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"description"}},
	})
	require.NoError(t, err)
	assert.Equal(t, []licensev1.Feature{licensev1.Feature_FEATURE_REPORTS}, again.GetPlan().GetExcludedFeatures(), "the refusal changed nothing")
}

func TestLicenseAdminService(t *testing.T) {
	t.Parallel()

	srv, e := newServer()
	ctx := as(t, "admin")

	created, err := srv.CreatePlan(ctx, &licensev1.CreatePlanRequest{Plan: &licensev1.Plan{
		Code: "chain", Name: "Chain", Price: 1490000, Currency: "VND", BillingCycle: licensev1.BillingCycle_BILLING_CYCLE_MONTHLY,
		Limits:           &licensev1.PlanLimits{MaxGarages: 10, MaxStaff: 100, MaxTransactionsPerDay: 1000},
		ExcludedFeatures: []licensev1.Feature{licensev1.Feature_FEATURE_REPORTS}, IsPublic: true, IsActive: true, SortOrder: 30,
	}})
	require.NoError(t, err)

	planID := created.GetPlan().GetId()
	assert.EqualValues(t, 10, created.GetPlan().GetLimits().GetMaxGarages())
	assert.Equal(t, []licensev1.Feature{licensev1.Feature_FEATURE_REPORTS}, created.GetPlan().GetExcludedFeatures())
	assert.Equal(t, []licensev1.Feature{
		licensev1.Feature_FEATURE_INVENTORY, licensev1.Feature_FEATURE_RECEIVABLES, licensev1.Feature_FEATURE_BOOKING,
	}, created.GetPlan().GetFeatures())

	// A plan created with nothing excluded includes every feature.
	every, err := srv.CreatePlan(ctx, &licensev1.CreatePlanRequest{Plan: &licensev1.Plan{
		Code: "everything", Name: "Everything", Currency: "VND", BillingCycle: licensev1.BillingCycle_BILLING_CYCLE_YEARLY,
		Limits: &licensev1.PlanLimits{MaxGarages: 1, MaxStaff: 1, MaxTransactionsPerDay: 1},
	}})
	require.NoError(t, err)
	assert.Empty(t, every.GetPlan().GetExcludedFeatures())
	assert.Len(t, every.GetPlan().GetFeatures(), 4)

	for name, feats := range map[string][]licensev1.Feature{
		"unspecified":        {licensev1.Feature_FEATURE_UNSPECIFIED},
		"a core feature":     {licensev1.Feature(1)}, // FEATURE_CUSTOMERS, deprecated: core since 12.1
		"an unknown feature": {99},
	} {
		_, err = srv.CreatePlan(ctx, &licensev1.CreatePlanRequest{Plan: &licensev1.Plan{Code: "x", ExcludedFeatures: feats}})
		assert.Equal(t, "VALIDATION_ERROR", reason(err), name)
	}

	// The included list is output only (D12): an old client that sends it is refused.
	_, err = srv.CreatePlan(ctx, &licensev1.CreatePlanRequest{Plan: &licensev1.Plan{Code: "x", Features: []licensev1.Feature{licensev1.Feature_FEATURE_REPORTS}}})
	assert.Equal(t, "VALIDATION_ERROR", reason(err))
	assert.Contains(t, status.Convert(err).Message(), "excludedFeatures")
	_, err = srv.CreatePlan(ctx, &licensev1.CreatePlanRequest{Plan: &licensev1.Plan{Code: "chain", Name: "Dup", Limits: &licensev1.PlanLimits{MaxGarages: 1, MaxTransactionsPerDay: 1}, Currency: "VND", BillingCycle: licensev1.BillingCycle_BILLING_CYCLE_YEARLY}})
	assert.Equal(t, "PLAN_CODE_TAKEN", reason(err))

	updated, err := srv.UpdatePlan(ctx, &licensev1.UpdatePlanRequest{
		PlanId: planID, Plan: &licensev1.Plan{Limits: &licensev1.PlanLimits{MaxStaff: 50}, IsActive: false},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"limits.max_staff", "is_active"}},
	})
	require.NoError(t, err)
	assert.EqualValues(t, 50, updated.GetPlan().GetLimits().GetMaxStaff())
	assert.EqualValues(t, 10, updated.GetPlan().GetLimits().GetMaxGarages())
	assert.False(t, updated.GetPlan().GetIsActive())

	for _, paths := range [][]string{{"limits.max_garages"}, {"limits.max_transactions_per_day"}, {"billing_cycle"}} {
		_, err = srv.UpdatePlan(ctx, &licensev1.UpdatePlanRequest{PlanId: planID, Plan: &licensev1.Plan{}, UpdateMask: &fieldmaskpb.FieldMask{Paths: paths}})
		assert.Equal(t, "VALIDATION_ERROR", reason(err), paths)
	}

	_, err = srv.UpdatePlan(ctx, &licensev1.UpdatePlanRequest{PlanId: planID, Plan: &licensev1.Plan{}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"id"}}})
	assert.Equal(t, "VALIDATION_ERROR", reason(err))
	_, err = srv.UpdatePlan(ctx, &licensev1.UpdatePlanRequest{PlanId: planID, Plan: &licensev1.Plan{Features: []licensev1.Feature{99}}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"features"}}})
	assert.Equal(t, "VALIDATION_ERROR", reason(err))
	_, err = srv.UpdatePlan(ctx, &licensev1.UpdatePlanRequest{PlanId: planID, Plan: &licensev1.Plan{ExcludedFeatures: []licensev1.Feature{licensev1.Feature(5)}}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"excluded_features"}}})
	assert.Equal(t, "VALIDATION_ERROR", reason(err), "a core feature cannot be excluded")

	updated, err = srv.UpdatePlan(ctx, &licensev1.UpdatePlanRequest{
		PlanId: planID, Plan: &licensev1.Plan{ExcludedFeatures: []licensev1.Feature{licensev1.Feature_FEATURE_INVENTORY, licensev1.Feature_FEATURE_REPORTS}},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"excluded_features"}},
	})
	require.NoError(t, err)
	assert.Equal(t, []licensev1.Feature{licensev1.Feature_FEATURE_INVENTORY, licensev1.Feature_FEATURE_REPORTS}, updated.GetPlan().GetExcludedFeatures())

	updated, err = srv.UpdatePlan(ctx, &licensev1.UpdatePlanRequest{
		PlanId: planID, Plan: &licensev1.Plan{Name: "Renamed"}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"name"}},
	})
	require.NoError(t, err)
	assert.Len(t, updated.GetPlan().GetExcludedFeatures(), 2, "a mask without excluded_features leaves them alone")

	_, err = srv.UpdatePlan(ctx, &licensev1.UpdatePlanRequest{PlanId: planID, Plan: &licensev1.Plan{}})
	assert.Equal(t, "VALIDATION_ERROR", reason(err), "every field without a mask")

	all, err := srv.ListAllPlans(ctx, &licensev1.ListAllPlansRequest{})
	require.NoError(t, err)
	assert.Len(t, all.GetData(), 6)
	assert.Len(t, all.GetFeatureCatalogue(), 4)

	require.NoError(t, e.StartTrial(ctx, "user-1"))
	e.Store.Emails["user-1"] = "owner@example.com"

	list, err := srv.ListSubscriptions(ctx, &licensev1.ListSubscriptionsRequest{Query: "owner", PageSize: 500})
	require.NoError(t, err)
	require.Len(t, list.GetData(), 1)
	assert.EqualValues(t, 100, list.GetPagination().GetPageSize())
	assert.EqualValues(t, 1, list.GetPagination().GetPage())
	assert.Equal(t, "owner@example.com", list.GetData()[0].GetUserEmail())

	list, err = srv.ListSubscriptions(ctx, &licensev1.ListSubscriptionsRequest{Status: licensev1.SubscriptionStatus_SUBSCRIPTION_STATUS_SUSPENDED, Page: 2})
	require.NoError(t, err)
	assert.Empty(t, list.GetData())
	assert.EqualValues(t, 20, list.GetPagination().GetPageSize())

	page, err := srv.ListSubscriptions(ctx, &licensev1.ListSubscriptionsRequest{})
	require.NoError(t, err)

	subID := page.GetData()[0].GetSubscription().GetId()

	extended, err := srv.ExtendSubscription(ctx, &licensev1.ExtendSubscriptionRequest{SubscriptionId: subID, Days: 30})
	require.NoError(t, err)
	assert.Equal(t, licensev1.SubscriptionStatus_SUBSCRIPTION_STATUS_TRIAL, extended.GetSubscription().GetStatus())
	assert.Nil(t, extended.GetSubscription().GetUsage())

	_, err = srv.ExtendSubscription(ctx, &licensev1.ExtendSubscriptionRequest{SubscriptionId: subID})
	assert.Equal(t, "VALIDATION_ERROR", reason(err))

	e.Store.Fail["subs.search"] = assert.AnError
	_, err = srv.ListSubscriptions(ctx, &licensev1.ListSubscriptionsRequest{})
	require.Error(t, err)
}

func TestPaymentReviewHandlers(t *testing.T) {
	t.Parallel()

	srv, e := newServer()
	owner, admin := as(t, "owner"), as(t, "admin")
	e.Store.Owners["g-1"] = "owner"

	require.NoError(t, e.StartTrial(owner, "owner"))

	created, err := srv.CreatePlanPaymentRequest(owner, &licensev1.CreatePlanPaymentRequestRequest{
		PlanId: "p-pro", Kind: licensev1.PlanPaymentKind_PLAN_PAYMENT_KIND_CHANGE,
	})
	require.NoError(t, err)

	id := created.GetRequest().GetId()

	got, err := srv.GetMyPlanPaymentRequest(owner, &licensev1.GetMyPlanPaymentRequestRequest{RequestId: id})
	require.NoError(t, err)
	assert.Equal(t, id, got.GetRequest().GetId())

	submit := &licensev1.SubmitPlanPaymentRequest{
		RequestId: id, PayerName: "A", TransferredAmount: 599000, PaidAt: timestamppb.Now(),
		Evidence: &licensev1.PaymentEvidence{Content: []byte("png"), ContentType: "image/png"},
	}
	_, err = srv.SubmitPlanPayment(owner, submit)
	require.NoError(t, err)

	detail, err := srv.GetPlanPaymentRequest(admin, &licensev1.GetPlanPaymentRequestRequest{RequestId: id})
	require.NoError(t, err)
	assert.NotNil(t, detail.GetRequest())

	rejected, err := srv.RejectPlanPayment(admin, &licensev1.RejectPlanPaymentRequest{RequestId: id, Reason: "not received"})
	require.NoError(t, err)
	assert.Equal(t, licensev1.PlanPaymentStatus_PLAN_PAYMENT_STATUS_REJECTED, rejected.GetRequest().GetStatus())

	again, err := srv.CreatePlanPaymentRequest(owner, &licensev1.CreatePlanPaymentRequestRequest{
		PlanId: "p-pro", Kind: licensev1.PlanPaymentKind_PLAN_PAYMENT_KIND_CHANGE,
	})
	require.NoError(t, err)

	cancelled, err := srv.CancelPlanPayment(owner, &licensev1.CancelPlanPaymentRequest{RequestId: again.GetRequest().GetId()})
	require.NoError(t, err)
	assert.Equal(t, licensev1.PlanPaymentStatus_PLAN_PAYMENT_STATUS_CANCELLED, cancelled.GetRequest().GetStatus())

	sub, err := srv.GetMySubscription(owner, &licensev1.GetMySubscriptionRequest{})
	require.NoError(t, err)

	adjusted, err := srv.AdjustCredit(admin, &licensev1.AdjustCreditRequest{SubscriptionId: sub.GetSubscription().GetId(), Amount: 5000, Note: "goodwill"})
	require.NoError(t, err)
	assert.EqualValues(t, 5000, adjusted.GetEntry().GetAmount())

	ledger, err := srv.ListMyCreditLedger(owner, &licensev1.ListMyCreditLedgerRequest{})
	require.NoError(t, err)
	assert.Len(t, ledger.GetData(), 1)

	settings, err := srv.GetPlatformPaymentSettings(admin, &licensev1.GetPlatformPaymentSettingsRequest{})
	require.NoError(t, err)
	assert.NotNil(t, settings.GetSettings())

	qr, err := srv.UploadPaymentQr(admin, &licensev1.UploadPaymentQrRequest{Content: []byte("png"), ContentType: "image/png"})
	require.NoError(t, err)
	assert.NotEmpty(t, qr.GetSettings().GetQrUrl())

	_, err = srv.GetMyPlanPaymentRequest(as(t, "stranger"), &licensev1.GetMyPlanPaymentRequestRequest{RequestId: id})
	assert.Equal(t, "NOT_FOUND", reason(err))
}

// The plan fields of the plan review: trial days and the counted kinds (FR-LIC-05).
func TestPlanTrialDaysAndCountedKinds(t *testing.T) {
	t.Parallel()

	srv, e := newServer()
	ctx := as(t, "admin")

	plan := &licensev1.Plan{
		Code: "pro2", Name: "Pro 2", Currency: "VND", BillingCycle: licensev1.BillingCycle_BILLING_CYCLE_YEARLY,
		Limits: &licensev1.PlanLimits{MaxGarages: 3, MaxStaff: 20, MaxTransactionsPerDay: 150}, IsActive: true,
	}

	created, err := srv.CreatePlan(ctx, &licensev1.CreatePlanRequest{Plan: plan})
	require.NoError(t, err)
	assert.Equal(t, []licensev1.TransactionKind{licensev1.TransactionKind_TRANSACTION_KIND_REPAIR_ORDER}, created.GetPlan().GetCountedTransactionKinds(),
		"left out, repair orders count")
	assert.Zero(t, created.GetPlan().GetTrialDays())

	plan.Code, plan.CountedTransactionKinds = "pro3", []licensev1.TransactionKind{
		licensev1.TransactionKind_TRANSACTION_KIND_QUOTE, licensev1.TransactionKind_TRANSACTION_KIND_SETTLEMENT,
	}

	created, err = srv.CreatePlan(ctx, &licensev1.CreatePlanRequest{Plan: plan})
	require.NoError(t, err)
	assert.Equal(t, plan.GetCountedTransactionKinds(), created.GetPlan().GetCountedTransactionKinds())

	updated, err := srv.UpdatePlan(ctx, &licensev1.UpdatePlanRequest{
		PlanId: created.GetPlan().GetId(), UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"counted_transaction_kinds"}},
		Plan: &licensev1.Plan{CountedTransactionKinds: []licensev1.TransactionKind{licensev1.TransactionKind_TRANSACTION_KIND_REPAIR_ORDER}},
	})
	require.NoError(t, err)
	assert.Equal(t, []licensev1.TransactionKind{licensev1.TransactionKind_TRANSACTION_KIND_REPAIR_ORDER}, updated.GetPlan().GetCountedTransactionKinds())

	_, err = srv.UpdatePlan(ctx, &licensev1.UpdatePlanRequest{
		PlanId: created.GetPlan().GetId(), UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"counted_transaction_kinds"}},
		Plan: &licensev1.Plan{CountedTransactionKinds: []licensev1.TransactionKind{99}},
	})
	assert.Equal(t, "VALIDATION_ERROR", reason(err))

	trial, err := srv.UpdatePlan(ctx, &licensev1.UpdatePlanRequest{
		PlanId: "p-trial", UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"trial_days"}}, Plan: &licensev1.Plan{TrialDays: 14},
	})
	require.NoError(t, err)
	assert.EqualValues(t, 14, trial.GetPlan().GetTrialDays())

	_, err = srv.UpdatePlan(ctx, &licensev1.UpdatePlanRequest{
		PlanId: created.GetPlan().GetId(), UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"trial_days"}}, Plan: &licensev1.Plan{TrialDays: 14},
	})
	assert.Equal(t, "VALIDATION_ERROR", reason(err), "only the trial plan has trial days")

	// The terms of a plan with subscribers are locked; its name is not.
	owner := as(t, "user-1")
	require.NoError(t, e.StartTrial(owner, "user-1"))

	quote, err := srv.CreatePlanPaymentRequest(owner, &licensev1.CreatePlanPaymentRequestRequest{
		PlanId: "p-pro", Kind: licensev1.PlanPaymentKind_PLAN_PAYMENT_KIND_CHANGE,
	})
	require.NoError(t, err)
	_, err = srv.SubmitPlanPayment(owner, &licensev1.SubmitPlanPaymentRequest{
		RequestId: quote.GetRequest().GetId(), PayerName: "A", TransferredAmount: quote.GetRequest().GetAmountDue(),
		PaymentMethod: licensev1.PaymentMethod_PAYMENT_METHOD_CASH, PaidAt: timestamppb.Now(),
	})
	require.NoError(t, err)
	_, err = srv.ApprovePlanPayment(ctx, &licensev1.ApprovePlanPaymentRequest{RequestId: quote.GetRequest().GetId()})
	require.NoError(t, err)

	_, err = srv.UpdatePlan(ctx, &licensev1.UpdatePlanRequest{
		PlanId: "p-pro", UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"price"}}, Plan: &licensev1.Plan{Price: 1},
	})
	assert.Equal(t, "PLAN_HAS_SUBSCRIBERS", reason(err))

	renamed, err := srv.UpdatePlan(ctx, &licensev1.UpdatePlanRequest{
		PlanId: "p-pro", UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"name"}}, Plan: &licensev1.Plan{Name: "Pro 2026"},
	})
	require.NoError(t, err)
	assert.Equal(t, "Pro 2026", renamed.GetPlan().GetName())

	// The trial plan always has subscribers and stays editable.
	_, err = srv.UpdatePlan(ctx, &licensev1.UpdatePlanRequest{
		PlanId: "p-trial", UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"billing_cycle"}},
		Plan: &licensev1.Plan{BillingCycle: licensev1.BillingCycle_BILLING_CYCLE_YEARLY},
	})
	require.NoError(t, err)
}

// Credit expiry, cash payments and the support contact reach the API (FR-LIC-07, FR-LIC-09, FR-LIC-10).
func TestCreditExpiryCashAndSupportContact(t *testing.T) {
	t.Parallel()

	srv, e := newServer()
	admin, owner := as(t, "admin"), as(t, "user-1")

	_, err := srv.UpdatePlatformPaymentSettings(admin, &licensev1.UpdatePlatformPaymentSettingsRequest{
		Settings:   &licensev1.PlatformPaymentSettings{SupportPhone: "0900000000", SupportEmail: "help@vietgara.vn", SupportZalo: "0900000001"},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"support_phone", "support_email", "support_zalo"}},
	})
	require.NoError(t, err)

	instructions, err := srv.GetPaymentInstructions(owner, &licensev1.GetPaymentInstructionsRequest{})
	require.NoError(t, err)
	assert.Equal(t, "0900000000", instructions.GetInstructions().GetSupportPhone())
	assert.Equal(t, "help@vietgara.vn", instructions.GetInstructions().GetSupportEmail())
	assert.Equal(t, "0900000001", instructions.GetInstructions().GetSupportZalo())

	require.NoError(t, e.StartTrial(owner, "user-1"))

	created, err := srv.CreatePlanPaymentRequest(owner, &licensev1.CreatePlanPaymentRequestRequest{
		PlanId: "p-pro", Kind: licensev1.PlanPaymentKind_PLAN_PAYMENT_KIND_CHANGE,
	})
	require.NoError(t, err)

	submitted, err := srv.SubmitPlanPayment(owner, &licensev1.SubmitPlanPaymentRequest{
		RequestId: created.GetRequest().GetId(), PayerName: "Nguyen Van A", TransferredAmount: created.GetRequest().GetAmountDue(),
		PaymentMethod: licensev1.PaymentMethod_PAYMENT_METHOD_CASH, PaidAt: timestamppb.Now(), CashNote: "received at the counter",
	})
	require.NoError(t, err)
	assert.Equal(t, licensev1.PaymentMethod_PAYMENT_METHOD_CASH, submitted.GetRequest().GetPaymentMethod())
	assert.Equal(t, "received at the counter", submitted.GetRequest().GetCashNote())

	_, err = srv.ApprovePlanPayment(admin, &licensev1.ApprovePlanPaymentRequest{RequestId: created.GetRequest().GetId(), Note: "cash"})
	require.NoError(t, err)

	sub, err := srv.GetMySubscription(owner, &licensev1.GetMySubscriptionRequest{})
	require.NoError(t, err)
	assert.Nil(t, sub.GetSubscription().GetNextCreditExpiry(), "no credit yet")

	_, err = srv.AdjustCredit(admin, &licensev1.AdjustCreditRequest{SubscriptionId: sub.GetSubscription().GetId(), Amount: 40000, Note: "goodwill"})
	require.NoError(t, err)

	sub, err = srv.GetMySubscription(owner, &licensev1.GetMySubscriptionRequest{})
	require.NoError(t, err)
	assert.WithinDuration(t, e.Now.AddDate(1, 0, 0), sub.GetSubscription().GetNextCreditExpiry().AsTime(), time.Minute)

	ledger, err := srv.ListMyCreditLedger(owner, &licensev1.ListMyCreditLedgerRequest{})
	require.NoError(t, err)
	require.NotEmpty(t, ledger.GetData())
	assert.EqualValues(t, 40000, ledger.GetData()[0].GetRemaining())
	assert.NotNil(t, ledger.GetData()[0].GetExpiresAt())

	// The credit lapses; the job writes an EXPIRED entry.
	e.Now = e.Now.AddDate(1, 1, 0)
	require.NoError(t, e.Expiry.Run(owner))

	ledger, err = srv.ListMyCreditLedger(owner, &licensev1.ListMyCreditLedgerRequest{})
	require.NoError(t, err)
	assert.Equal(t, licensev1.CreditEntryKind_CREDIT_ENTRY_KIND_EXPIRED, ledger.GetData()[0].GetKind())
	assert.EqualValues(t, -40000, ledger.GetData()[0].GetAmount())
}
