package domain

import (
	"errors"
	"slices"
	"time"

	"github.com/viettechno/vietgara-backend/internal/platform/feature"
)

// LimitType names a countable resource capped by a plan.
type LimitType string

// Valid LimitType values.
const (
	LimitGarages      LimitType = "max_garages"
	LimitStaff        LimitType = "max_staff"
	LimitTransactions LimitType = "max_transactions_per_day"
)

// ErrUnknownLimit is returned for a LimitType the plan does not define.
var ErrUnknownLimit = errors.New("unknown plan limit")

// Entitlements is what an owner's garages may currently use, derived from
// the owner's subscription. It is the value stored in the entitlement
// cache (LLD Section 3.3).
type Entitlements struct {
	UserID   string             `json:"user_id"`
	Status   SubscriptionStatus `json:"status"`
	PlanCode string             `json:"plan_code"`
	// ExcludedFeatures are the features the plan leaves out, so a feature a
	// deploy adds is included at once, without waiting for the cache TTL.
	ExcludedFeatures      []Feature `json:"excluded_features"`
	MaxGarages            int       `json:"max_garages"`
	MaxStaff              int       `json:"max_staff"`
	MaxTransactionsPerDay int       `json:"max_transactions_per_day"`
	// CountedKinds are the document kinds counted against the daily limit.
	CountedKinds     []TransactionKind `json:"counted_kinds"`
	CurrentPeriodEnd time.Time         `json:"current_period_end"`
}

// NewEntitlements derives an owner's entitlements from the subscription:
// the plan's excluded features and limits. A locked subscription has no
// features at all (Features reports none).
func NewEntitlements(s *Subscription) *Entitlements {
	return &Entitlements{
		UserID:                s.UserID,
		Status:                s.Status,
		PlanCode:              s.Plan.Code,
		ExcludedFeatures:      feature.Normalize(s.Plan.ExcludedFeatures),
		MaxGarages:            s.Plan.MaxGarages,
		MaxStaff:              s.Plan.MaxStaff,
		MaxTransactionsPerDay: s.Plan.MaxTransactionsPerDay,
		CountedKinds:          NormalizeTransactionKinds(s.Plan.CountedKinds),
		CurrentPeriodEnd:      s.CurrentPeriodEnd,
	}
}

// CountsTransaction reports whether a document of kind counts against the
// daily transaction limit.
func (e *Entitlements) CountsTransaction(kind TransactionKind) bool {
	return slices.Contains(e.CountedKinds, kind)
}

// ReadOnly reports whether writes are blocked.
func (e *Entitlements) ReadOnly() bool {
	return !e.Status.AllowsWrites()
}

// Features lists the features the owner's garages may use, in display order:
// the catalogue minus the plan's exclusions, and none while the subscription
// is locked.
func (e *Entitlements) Features() []Feature {
	if !e.Status.AllowsReads() {
		return []Feature{}
	}

	return feature.Without(e.ExcludedFeatures)
}

// Includes reports whether the owner's plan includes f, whatever the state of
// the subscription: core, or any catalogue feature the plan does not exclude.
func (e *Entitlements) Includes(f Feature) bool {
	return f == feature.Core || f.IsValid() && !slices.Contains(e.ExcludedFeatures, f)
}

// Limit returns the value of limit.
func (e *Entitlements) Limit(limit LimitType) (int, error) {
	switch limit {
	case LimitGarages:
		return e.MaxGarages, nil
	case LimitStaff:
		return e.MaxStaff, nil
	case LimitTransactions:
		return e.MaxTransactionsPerDay, nil
	default:
		return 0, ErrUnknownLimit
	}
}

// WithinLimit reports whether an owner currently using count units of
// limit may add one more.
func (e *Entitlements) WithinLimit(limit LimitType, count int) (bool, error) {
	allowed, err := e.Limit(limit)
	if err != nil {
		return false, err
	}

	return count < allowed, nil
}
