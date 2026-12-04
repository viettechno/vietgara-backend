package handler

import (
	"time"

	commonv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/common/v1"
	licensev1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/license/v1"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/viettechno/vietgara-backend/internal/license/domain"
	"github.com/viettechno/vietgara-backend/internal/license/usecase"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
	"github.com/viettechno/vietgara-backend/pkg/converter"
)

var statuses = map[domain.SubscriptionStatus]licensev1.SubscriptionStatus{
	domain.StatusTrial:     licensev1.SubscriptionStatus_SUBSCRIPTION_STATUS_TRIAL,
	domain.StatusActive:    licensev1.SubscriptionStatus_SUBSCRIPTION_STATUS_ACTIVE,
	domain.StatusPastDue:   licensev1.SubscriptionStatus_SUBSCRIPTION_STATUS_PAST_DUE,
	domain.StatusSuspended: licensev1.SubscriptionStatus_SUBSCRIPTION_STATUS_SUSPENDED,
	domain.StatusCancelled: licensev1.SubscriptionStatus_SUBSCRIPTION_STATUS_CANCELLED,
}

func statusFromProto(s licensev1.SubscriptionStatus) domain.SubscriptionStatus {
	for d, p := range statuses {
		if p == s {
			return d
		}
	}

	return ""
}

var features = map[domain.Feature]licensev1.Feature{
	domain.FeatureInventory:   licensev1.Feature_FEATURE_INVENTORY,
	domain.FeatureReceivables: licensev1.Feature_FEATURE_RECEIVABLES,
	domain.FeatureReports:     licensev1.Feature_FEATURE_REPORTS,
	domain.FeatureBooking:     licensev1.Feature_FEATURE_BOOKING,
}

// featureCatalogue is every excludable feature in display order, for the plan
// forms of the clients.
var featureCatalogue = domain.AllFeatures

func featuresToProto(in []domain.Feature) []licensev1.Feature {
	out := make([]licensev1.Feature, 0, len(in))
	for _, f := range in {
		out = append(out, features[f])
	}

	return out
}

// featuresFromProto maps the features of a request; a value outside the
// catalogue (unspecified, or one of the five that became core) is refused.
func featuresFromProto(in []licensev1.Feature) ([]domain.Feature, bool) {
	out := make([]domain.Feature, 0, len(in))

	for _, p := range in {
		found := false

		for d, candidate := range features {
			if candidate == p {
				out = append(out, d)
				found = true
			}
		}

		if !found {
			return nil, false
		}
	}

	return out, true
}

func cycleToProto(c domain.BillingCycle) licensev1.BillingCycle {
	if c == domain.BillingCycleYearly {
		return licensev1.BillingCycle_BILLING_CYCLE_YEARLY
	}

	return licensev1.BillingCycle_BILLING_CYCLE_MONTHLY
}

func cycleFromProto(c licensev1.BillingCycle) domain.BillingCycle {
	switch c {
	case licensev1.BillingCycle_BILLING_CYCLE_MONTHLY:
		return domain.BillingCycleMonthly
	case licensev1.BillingCycle_BILLING_CYCLE_YEARLY:
		return domain.BillingCycleYearly
	case licensev1.BillingCycle_BILLING_CYCLE_UNSPECIFIED:
		return ""
	default:
		return ""
	}
}

var transactionKinds = map[domain.TransactionKind]licensev1.TransactionKind{
	domain.TransactionRepairOrder: licensev1.TransactionKind_TRANSACTION_KIND_REPAIR_ORDER,
	domain.TransactionQuote:       licensev1.TransactionKind_TRANSACTION_KIND_QUOTE,
	domain.TransactionSettlement:  licensev1.TransactionKind_TRANSACTION_KIND_SETTLEMENT,
}

func transactionKindsToProto(in []domain.TransactionKind) []licensev1.TransactionKind {
	out := make([]licensev1.TransactionKind, 0, len(in))
	for _, k := range in {
		out = append(out, transactionKinds[k])
	}

	return out
}

// transactionKindsByProto is transactionKinds the other way round.
var transactionKindsByProto = func() map[licensev1.TransactionKind]domain.TransactionKind {
	out := make(map[licensev1.TransactionKind]domain.TransactionKind, len(transactionKinds))
	for k, v := range transactionKinds {
		out[v] = k
	}

	return out
}()

func transactionKindsFromProto(in []licensev1.TransactionKind) ([]domain.TransactionKind, bool) {
	out := make([]domain.TransactionKind, 0, len(in))

	for _, p := range in {
		k, ok := transactionKindsByProto[p]
		if !ok {
			return nil, false
		}

		out = append(out, k)
	}

	return out, true
}

func planToProto(p *domain.Plan) *licensev1.Plan {
	return &licensev1.Plan{
		Id:                      p.ID,
		Code:                    p.Code,
		Name:                    p.Name,
		Description:             p.Description,
		Price:                   p.Price,
		Currency:                p.Currency,
		BillingCycle:            cycleToProto(p.BillingCycle),
		Limits:                  limitsToProto(p.MaxGarages, p.MaxStaff, p.MaxTransactionsPerDay),
		TrialDays:               int32(p.TrialDays), //nolint:gosec // a trial lasts days
		Features:                featuresToProto(p.Features()),
		ExcludedFeatures:        featuresToProto(p.ExcludedFeatures),
		CountedTransactionKinds: transactionKindsToProto(p.CountedKinds),
		IsPublic:                p.Public,
		IsActive:                p.Active,
		SortOrder:               int32(p.SortOrder), //nolint:gosec // small catalogue ordinal
		CreatedAt:               converter.TimeToProto(p.CreatedAt),
		UpdatedAt:               converter.TimeToProto(p.UpdatedAt),
	}
}

func plansToProto(plans []*domain.Plan) []*licensev1.Plan {
	out := make([]*licensev1.Plan, 0, len(plans))
	for _, p := range plans {
		out = append(out, planToProto(p))
	}

	return out
}

func limitsToProto(garages, staff, transactions int) *licensev1.PlanLimits {
	return &licensev1.PlanLimits{
		MaxGarages:            int32(garages),      //nolint:gosec // plan limits are small
		MaxStaff:              int32(staff),        //nolint:gosec // plan limits are small
		MaxTransactionsPerDay: int32(transactions), //nolint:gosec // plan limits are small
	}
}

func subscriptionToProto(s *domain.Subscription, usage *usecase.Usage) *licensev1.Subscription {
	out := &licensev1.Subscription{
		Id:                 s.ID,
		UserId:             s.UserID,
		Status:             statuses[s.Status],
		Plan:               planToProto(s.Plan),
		CurrentPeriodStart: converter.TimeToProto(s.CurrentPeriodStart),
		CurrentPeriodEnd:   converter.TimeToProto(s.CurrentPeriodEnd),
		AutoRenew:          s.AutoRenew,
		CreatedAt:          converter.TimeToProto(s.CreatedAt),
		UpdatedAt:          converter.TimeToProto(s.UpdatedAt),
	}

	if s.TrialEndAt != nil {
		out.TrialEndAt = converter.TimeToProto(*s.TrialEndAt)
	}

	if s.GracePeriodEnd != nil {
		out.GracePeriodEnd = converter.TimeToProto(*s.GracePeriodEnd)
	}

	out.CreditBalance, out.PeriodPaidAmount = s.CreditBalance, s.PeriodPaidAmount

	if s.NextCreditExpiry != nil {
		out.NextCreditExpiry = converter.TimeToProto(*s.NextCreditExpiry)
	}

	if usage != nil {
		out.Usage = usageToProto(*usage)
	}

	return out
}

// entitlementsToProto is what a garage's members see of its plan: the
// entitlements and the owner's subscription without payment details (no price,
// credit or payment request) with the owner's usage.
func entitlementsToProto(garageID string, s *domain.Subscription, usage usecase.Usage, canChangePlan bool) *licensev1.Entitlements {
	e := domain.NewEntitlements(s)

	out := &licensev1.Entitlements{
		GarageId:         garageID,
		Status:           statuses[e.Status],
		PlanCode:         e.PlanCode,
		PlanName:         s.Plan.Name,
		Features:         featuresToProto(e.Features()),
		Limits:           limitsToProto(e.MaxGarages, e.MaxStaff, e.MaxTransactionsPerDay),
		Usage:            usageToProto(usage),
		ReadOnly:         e.ReadOnly(),
		CurrentPeriodEnd: converter.TimeToProto(e.CurrentPeriodEnd),
		CanChangePlan:    canChangePlan,
	}

	if s.TrialEndAt != nil {
		out.TrialEndAt = converter.TimeToProto(*s.TrialEndAt)
	}

	return out
}

func listSubscriptionsToProto(page *usecase.SubscriptionPage, pageNo, pageSize int) *licensev1.ListSubscriptionsResponse {
	resp := &licensev1.ListSubscriptionsResponse{
		Data:       make([]*licensev1.SubscriptionSummary, 0, len(page.Items)),
		Pagination: paginationOf(page.Total, pageNo, pageSize),
	}

	for _, item := range page.Items {
		resp.Data = append(resp.Data, &licensev1.SubscriptionSummary{
			Subscription: subscriptionToProto(item.Subscription, nil),
			UserEmail:    item.Email,
			UserName:     item.FullName,
		})
	}

	return resp
}

const pathLimits = "limits"

// planSettable are the plan fields admins may set; code only on create.
var planSettable = []string{
	"code", "name", "description", "price", "currency", "billing_cycle", pathLimits, "excluded_features", "is_public", "is_active", "sort_order",
	"trial_days", "counted_transaction_kinds",
}

// planSetters copy one masked field of the API plan into PlanFields.
var planSetters = map[string]func(f *usecase.PlanFields, in *licensev1.Plan) error{
	"code": func(f *usecase.PlanFields, in *licensev1.Plan) error { f.Code = new(in.GetCode()); return nil },
	"name": func(f *usecase.PlanFields, in *licensev1.Plan) error { f.Name = new(in.GetName()); return nil },
	"description": func(f *usecase.PlanFields, in *licensev1.Plan) error {
		f.Description = new(in.GetDescription())
		return nil
	},
	"price":    func(f *usecase.PlanFields, in *licensev1.Plan) error { f.Price = new(in.GetPrice()); return nil },
	"currency": func(f *usecase.PlanFields, in *licensev1.Plan) error { f.Currency = new(in.GetCurrency()); return nil },
	"billing_cycle": func(f *usecase.PlanFields, in *licensev1.Plan) error {
		f.BillingCycle = new(cycleFromProto(in.GetBillingCycle()))
		return nil
	},
	"is_public": func(f *usecase.PlanFields, in *licensev1.Plan) error { f.Public = new(in.GetIsPublic()); return nil },
	"is_active": func(f *usecase.PlanFields, in *licensev1.Plan) error { f.Active = new(in.GetIsActive()); return nil },
	"sort_order": func(f *usecase.PlanFields, in *licensev1.Plan) error {
		f.SortOrder = new(int(in.GetSortOrder()))
		return nil
	},
	pathLimits: func(f *usecase.PlanFields, in *licensev1.Plan) error {
		setLimits(f, in.GetLimits(), pathLimits)
		return nil
	},
	"limits.max_garages": func(f *usecase.PlanFields, in *licensev1.Plan) error {
		setLimits(f, in.GetLimits(), "limits.max_garages")
		return nil
	},
	"limits.max_staff": func(f *usecase.PlanFields, in *licensev1.Plan) error {
		setLimits(f, in.GetLimits(), "limits.max_staff")
		return nil
	},
	"limits.max_transactions_per_day": func(f *usecase.PlanFields, in *licensev1.Plan) error {
		setLimits(f, in.GetLimits(), "limits.max_transactions_per_day")
		return nil
	},
	"trial_days": func(f *usecase.PlanFields, in *licensev1.Plan) error {
		f.TrialDays = new(int(in.GetTrialDays()))
		return nil
	},
	"counted_transaction_kinds": func(f *usecase.PlanFields, in *licensev1.Plan) error {
		kinds, ok := transactionKindsFromProto(in.GetCountedTransactionKinds())
		if !ok {
			return apperror.Validation("countedTransactionKinds", apperror.IssueInvalid, "unknown transaction kind")
		}

		f.CountedKinds = &kinds

		return nil
	},
	"excluded_features": func(f *usecase.PlanFields, in *licensev1.Plan) error {
		feats, ok := featuresFromProto(in.GetExcludedFeatures())
		if !ok {
			return apperror.Validation("excludedFeatures", apperror.IssueInvalid, "excludedFeatures: unknown feature, or a core feature that no plan excludes")
		}

		f.ExcludedFeatures = &feats

		return nil
	},
	// features is the output-only list of included features: refused, so an
	// admin client that does not know excluded_features cannot drop a feature
	// by accident.
	"features": func(*usecase.PlanFields, *licensev1.Plan) error { return errFeaturesOutputOnly() },
}

func errFeaturesOutputOnly() error {
	return apperror.Validation("features", apperror.IssueInvalid, "output only; send excludedFeatures")
}

func planFields(in *licensev1.Plan, paths []string) (usecase.PlanFields, error) {
	var f usecase.PlanFields

	for _, path := range paths {
		set, ok := planSetters[path]
		if !ok {
			return f, apperror.Validation("updateMask", apperror.IssueInvalid, "field "+path+" cannot be updated")
		}

		if err := set(&f, in); err != nil {
			return f, err
		}
	}

	return f, nil
}

func setLimits(f *usecase.PlanFields, limits *licensev1.PlanLimits, path string) {
	if path == pathLimits || path == "limits.max_garages" {
		f.MaxGarages = new(int(limits.GetMaxGarages()))
	}

	if path == pathLimits || path == "limits.max_staff" {
		f.MaxStaff = new(int(limits.GetMaxStaff()))
	}

	if path == pathLimits || path == "limits.max_transactions_per_day" {
		f.MaxTransactionsPerDay = new(int(limits.GetMaxTransactionsPerDay()))
	}
}

var paymentKinds = map[domain.PaymentKind]licensev1.PlanPaymentKind{
	domain.PaymentChange: licensev1.PlanPaymentKind_PLAN_PAYMENT_KIND_CHANGE,
	domain.PaymentRenew:  licensev1.PlanPaymentKind_PLAN_PAYMENT_KIND_RENEW,
}

var paymentStatuses = map[domain.PaymentStatus]licensev1.PlanPaymentStatus{
	domain.PaymentAwaitingPayment: licensev1.PlanPaymentStatus_PLAN_PAYMENT_STATUS_AWAITING_PAYMENT,
	domain.PaymentSubmitted:       licensev1.PlanPaymentStatus_PLAN_PAYMENT_STATUS_SUBMITTED,
	domain.PaymentApproved:        licensev1.PlanPaymentStatus_PLAN_PAYMENT_STATUS_APPROVED,
	domain.PaymentRejected:        licensev1.PlanPaymentStatus_PLAN_PAYMENT_STATUS_REJECTED,
	domain.PaymentCancelled:       licensev1.PlanPaymentStatus_PLAN_PAYMENT_STATUS_CANCELLED,
}

func paymentStatusFromProto(s licensev1.PlanPaymentStatus) domain.PaymentStatus {
	for status, proto := range paymentStatuses {
		if proto == s {
			return status
		}
	}

	return ""
}

var creditKinds = map[domain.CreditEntryKind]licensev1.CreditEntryKind{
	domain.CreditEarned:     licensev1.CreditEntryKind_CREDIT_ENTRY_KIND_EARNED,
	domain.CreditApplied:    licensev1.CreditEntryKind_CREDIT_ENTRY_KIND_APPLIED,
	domain.CreditAdjustment: licensev1.CreditEntryKind_CREDIT_ENTRY_KIND_ADJUSTMENT,
	domain.CreditExpired:    licensev1.CreditEntryKind_CREDIT_ENTRY_KIND_EXPIRED,
}

var paymentMethods = map[domain.PaymentMethod]licensev1.PaymentMethod{
	domain.PaymentBankTransfer: licensev1.PaymentMethod_PAYMENT_METHOD_BANK_TRANSFER,
	domain.PaymentCash:         licensev1.PaymentMethod_PAYMENT_METHOD_CASH,
}

// paymentMethodFromProto maps the declared method; unspecified is a bank
// transfer, the default.
func paymentMethodFromProto(m licensev1.PaymentMethod) domain.PaymentMethod {
	for k, v := range paymentMethods {
		if v == m {
			return k
		}
	}

	return domain.PaymentBankTransfer
}

func paymentRequestToProto(v usecase.RequestView) *licensev1.PlanPaymentRequest {
	r := v.Request

	out := &licensev1.PlanPaymentRequest{
		Id: r.ID, Kind: paymentKinds[r.Kind], Status: paymentStatuses[r.Status], Reference: r.Reference,
		QuotedAmount: r.QuotedAmount, CreditApplied: r.CreditApplied, AmountDue: r.AmountDue, CreditSurplus: r.CreditSurplus,
		PeriodDays: int32(r.PeriodDays), UnusedDays: int32(r.UnusedDays), //nolint:gosec // days of a period
		Instructions: &licensev1.PaymentInstructions{
			BankName: r.Instructions.BankName, AccountNumber: r.Instructions.AccountNumber,
			AccountHolder: r.Instructions.AccountHolder, Branch: r.Instructions.Branch,
			TransferInstructions: r.Instructions.TransferInstructions, QrUrl: v.QRURL,
			SupportPhone: r.Instructions.SupportPhone, SupportEmail: r.Instructions.SupportEmail,
			SupportZalo: r.Instructions.SupportZalo,
		},
		PaymentMethod: paymentMethods[r.PaymentMethod], CashNote: r.CashNote,
		PayerName: r.PayerName, PayerBank: r.PayerBank, PayerAccount: r.PayerAccount,
		BankTransactionRef: r.BankTransactionRef, EvidenceUrl: v.EvidenceURL, AmountMismatch: r.AmountMismatch,
		ReviewNote: r.ReviewNote, RejectionReason: r.RejectionReason, CreatedAt: converter.TimeToProto(r.CreatedAt),
	}

	if r.Plan != nil {
		out.Plan = planToProto(r.Plan)
	}

	if r.TransferredAmount != nil {
		out.TransferredAmount = *r.TransferredAmount
	}

	for target, at := range map[**timestamppb.Timestamp]*time.Time{
		&out.PaidAt: r.PaidAt, &out.SubmittedAt: r.SubmittedAt, &out.ReviewedAt: r.ReviewedAt,
	} {
		if at != nil {
			*target = converter.TimeToProto(*at)
		}
	}

	return out
}

func creditEntryToProto(e *domain.CreditEntry) *licensev1.CreditLedgerEntry {
	out := &licensev1.CreditLedgerEntry{
		Kind: creditKinds[e.Kind], Amount: e.Amount, BalanceAfter: e.BalanceAfter,
		PlanPaymentRequestId: e.PlanPaymentRequestID, Note: e.Note, CreatedAt: converter.TimeToProto(e.CreatedAt),
		Remaining: e.Remaining,
	}
	if e.ExpiresAt != nil {
		out.ExpiresAt = converter.TimeToProto(*e.ExpiresAt)
	}

	return out
}

func settingsToProto(v usecase.SettingsView) *licensev1.PlatformPaymentSettings {
	s := v.Settings

	return &licensev1.PlatformPaymentSettings{
		BankName: s.BankName, AccountNumber: s.AccountNumber, AccountHolder: s.AccountHolder, Branch: s.Branch,
		TransferInstructions: s.TransferInstructions, QrUrl: v.QRURL, UpdatedAt: converter.TimeToProto(s.UpdatedAt),
		SupportPhone: s.SupportPhone, SupportEmail: s.SupportEmail, SupportZalo: s.SupportZalo,
	}
}

func reviewDetailToProto(d usecase.ReviewDetail) *licensev1.AdminPlanPaymentRequest {
	return &licensev1.AdminPlanPaymentRequest{
		Request: paymentRequestToProto(d.RequestView), SubscriptionId: d.SubscriptionID, UserEmail: d.Email, UserName: d.FullName,
		CurrentPlan: planToProto(d.CurrentPlan), Usage: usageToProto(d.Usage),
	}
}

func usageToProto(u usecase.Usage) *licensev1.Usage {
	return &licensev1.Usage{
		Garages: int32(u.Garages), Staff: int32(u.Staff), TransactionsToday: int32(u.TransactionsToday), //nolint:gosec // bounded by plan limits
	}
}

func paginationOf(total, page, pageSize int) *commonv1.Pagination {
	return &commonv1.Pagination{Total: int32(total), Page: int32(page), PageSize: int32(pageSize)} //nolint:gosec // bounded
}
