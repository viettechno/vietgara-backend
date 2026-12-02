// Package domain contains pure business types for the License Management
// module (HLD module #3). See LLD Section 3.1.
package domain

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/viettechno/vietgara-backend/internal/platform/feature"
)

// TrialPlanCode is the plan every new owner starts on (FR-LIC-01).
const TrialPlanCode = "trial"

// MaxTrialDays bounds the trial length an admin may set (ten years): a larger
// value would push the trial's end past what the database can store.
const MaxTrialDays = 3650

// TransactionKind is a kind of business document a plan may count against
// its daily transaction limit (the Postgres transaction_kind enum). A new
// module that should count adds a value here and one call in its use case.
type TransactionKind string

// Valid TransactionKind values.
const (
	TransactionRepairOrder TransactionKind = "repair_order"
	TransactionQuote       TransactionKind = "quote"
	TransactionSettlement  TransactionKind = "settlement"
)

// AllTransactionKinds lists every kind in display order.
var AllTransactionKinds = []TransactionKind{TransactionRepairOrder, TransactionQuote, TransactionSettlement}

// IsValid reports whether k is a defined kind.
func (k TransactionKind) IsValid() bool { return slices.Contains(AllTransactionKinds, k) }

// NormalizeTransactionKinds de-duplicates kinds in display order.
func NormalizeTransactionKinds(kinds []TransactionKind) []TransactionKind {
	out := make([]TransactionKind, 0, len(kinds))

	for _, k := range AllTransactionKinds {
		if slices.Contains(kinds, k) {
			out = append(out, k)
		}
	}

	return out
}

// BillingCycle is how often a plan is billed.
type BillingCycle string

// Valid BillingCycle values.
const (
	BillingCycleMonthly BillingCycle = "monthly"
	BillingCycleYearly  BillingCycle = "yearly"
)

// IsValid reports whether b is a defined cycle.
func (b BillingCycle) IsValid() bool {
	return b == BillingCycleMonthly || b == BillingCycleYearly
}

// PeriodEnd returns when a billing period starting at start ends.
func (b BillingCycle) PeriodEnd(start time.Time) time.Time {
	if b == BillingCycleYearly {
		return start.AddDate(1, 0, 0)
	}

	return start.AddDate(0, 1, 0)
}

// Feature is a module a plan may exclude (the Postgres plan_feature enum). It
// is the platform type, shared with the request middleware.
type Feature = feature.Feature

// Features a plan may exclude.
const (
	FeatureInventory   = feature.Inventory
	FeatureReceivables = feature.Receivables
	FeatureReports     = feature.Reports
	FeatureBooking     = feature.Booking
)

// AllFeatures lists every excludable feature in display order.
var AllFeatures = feature.Catalogue

// Plan is a subscription plan offered by the platform (Database Design
// Section 6.3). Price is in the smallest currency unit. Limits apply to
// all garages of the subscribing owner.
type Plan struct {
	ID                    string
	Code                  string
	Name                  string
	Description           string
	Price                 int64
	Currency              string
	BillingCycle          BillingCycle
	MaxGarages            int
	MaxStaff              int
	MaxTransactionsPerDay int
	// CountedKinds are the document kinds that count against
	// MaxTransactionsPerDay; other kinds are neither counted nor limited.
	CountedKinds []TransactionKind
	// TrialDays is the length of the trial in days; only the trial plan has
	// it, and it applies to trials started afterwards.
	TrialDays int
	// ExcludedFeatures are the features the plan leaves out; a plan includes
	// every other feature of the catalogue, so a feature added later is in
	// every existing plan. The trial excludes none.
	ExcludedFeatures []Feature
	// Public plans are offered to owners; the trial is not.
	Public bool
	// Inactive plans cannot be chosen; subscribers keep them.
	Active    bool
	SortOrder int
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Selectable reports whether owners may switch to the plan.
func (p *Plan) Selectable() bool {
	return p.Public && p.Active && p.Code != TrialPlanCode
}

// CountsTransaction reports whether a document of kind counts against the
// plan's daily transaction limit.
func (p *Plan) CountsTransaction(kind TransactionKind) bool {
	return slices.Contains(p.CountedKinds, kind)
}

// SameTerms reports whether o offers the same commercial terms as p: price,
// currency, billing cycle, limits, counted kinds and excluded features. The name,
// description, visibility, availability and order are not terms. A plan with
// subscribers keeps its terms (the trial plan, which every owner starts on,
// excepted), so changing them means a new plan.
func (p *Plan) SameTerms(o *Plan) bool {
	return p.Price == o.Price && strings.EqualFold(p.Currency, o.Currency) && p.BillingCycle == o.BillingCycle &&
		p.MaxGarages == o.MaxGarages && p.MaxStaff == o.MaxStaff && p.MaxTransactionsPerDay == o.MaxTransactionsPerDay &&
		sameSet(NormalizeTransactionKinds(p.CountedKinds), NormalizeTransactionKinds(o.CountedKinds)) &&
		sameSet(feature.Normalize(p.ExcludedFeatures), feature.Normalize(o.ExcludedFeatures))
}

func sameSet[T comparable](a, b []T) bool {
	return len(a) == len(b) && !slices.ContainsFunc(a, func(x T) bool { return !slices.Contains(b, x) })
}

// Includes reports whether the plan includes f: core, or any catalogue
// feature it does not exclude.
func (p *Plan) Includes(f Feature) bool {
	return f == feature.Core || f.IsValid() && !slices.Contains(p.ExcludedFeatures, f)
}

// RegainsFeature reports whether changing from plan from to plan to brings f
// back: from leaves it out and to includes it. A plan that always included
// the feature (the trial, or a plan sold with every feature) is no transition.
func RegainsFeature(from, to *Plan, f Feature) bool {
	return from != nil && to != nil && !from.Includes(f) && to.Includes(f)
}

// Features lists the features the plan includes, in display order.
func (p *Plan) Features() []Feature { return feature.Without(p.ExcludedFeatures) }

var planCode = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,49}$`)

// Validate checks a plan an admin creates or edits (FR-LIC-05).
func (p *Plan) Validate() error {
	switch {
	case !planCode.MatchString(p.Code):
		return InvalidPlanError("code")
	case strings.TrimSpace(p.Name) == "" || len(p.Name) > 100:
		return InvalidPlanError("name")
	case p.Price < 0:
		return InvalidPlanError("price")
	case len(p.Currency) != 3:
		return InvalidPlanError("currency")
	case !p.BillingCycle.IsValid():
		return InvalidPlanError("billingCycle")
	case p.MaxGarages < 1:
		return InvalidPlanError("limits.maxGarages")
	case p.MaxStaff < 0:
		return InvalidPlanError("limits.maxStaff")
	case p.MaxTransactionsPerDay < 1:
		return InvalidPlanError("limits.maxTransactionsPerDay")
	}

	if err := p.validateTrialAndKinds(); err != nil {
		return err
	}

	return p.validateExcludedFeatures()
}

// validateExcludedFeatures refuses a value outside the catalogue (core
// features cannot be excluded) and any exclusion on the trial plan, which
// always includes every feature (FR-LIC-01).
func (p *Plan) validateExcludedFeatures() error {
	for _, f := range p.ExcludedFeatures {
		if !f.IsValid() {
			return InvalidPlanError("excludedFeatures")
		}
	}

	if p.Code == TrialPlanCode && len(p.ExcludedFeatures) > 0 {
		return InvalidPlanError("excludedFeatures")
	}

	return nil
}

// validateTrialAndKinds checks the trial length (only the trial plan has one)
// and the counted transaction kinds.
func (p *Plan) validateTrialAndKinds() error {
	if p.Code == TrialPlanCode && (p.TrialDays < 1 || p.TrialDays > MaxTrialDays) || p.Code != TrialPlanCode && p.TrialDays != 0 {
		return InvalidPlanError("trialDays")
	}

	for _, k := range p.CountedKinds {
		if !k.IsValid() {
			return InvalidPlanError("countedTransactionKinds")
		}
	}

	return nil
}
