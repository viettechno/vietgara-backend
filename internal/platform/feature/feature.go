// Package feature names the product features a plan may exclude (Release
// 12.1, LLD 3.5). Everything else a garage needs is core and is never
// excluded. It sits in the platform layer so the request middleware, the
// modules' policy tables and the License module share one type without any of
// them importing the License module.
package feature

import (
	"context"
	"log/slog"
	"slices"

	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

// Feature is a module a garage's plan may exclude, or Core.
type Feature string

// Features. Core is not a catalogue entry: it marks an RPC that no plan can
// exclude. The others are the Postgres plan_feature enum.
const (
	Core        Feature = "core"
	Inventory   Feature = "inventory"
	Receivables Feature = "receivables"
	Reports     Feature = "reports"
	Booking     Feature = "booking"
)

// Catalogue lists every excludable feature in display order. A release that
// adds a feature appends it here (and to the plan_feature enum).
var Catalogue = []Feature{Inventory, Receivables, Reports, Booking}

// IsValid reports whether f is an excludable feature (Core is not).
func (f Feature) IsValid() bool { return slices.Contains(Catalogue, f) }

// Normalize keeps the catalogue features of in, de-duplicated, in display
// order.
func Normalize(in []Feature) []Feature {
	out := make([]Feature, 0, len(in))

	for _, f := range Catalogue {
		if slices.Contains(in, f) {
			out = append(out, f)
		}
	}

	return out
}

// Without returns the catalogue minus excluded, in display order: the features
// a plan includes.
func Without(excluded []Feature) []Feature {
	out := make([]Feature, 0, len(Catalogue))

	for _, f := range Catalogue {
		if !slices.Contains(excluded, f) {
			out = append(out, f)
		}
	}

	return out
}

// Checker answers whether a garage's plan includes a feature; the License
// module implements it for the code that runs outside the request
// interceptor: public pages, user-level calls, jobs and e-mails (LLD 3.4).
type Checker interface {
	HasFeature(ctx context.Context, garageID string, f Feature) (bool, error)
}

// Allowed asks c whether the garage's plan includes f. Licensing must not
// take a feature down, so a failed lookup (or no checker) allows it and logs a
// warning, as the request interceptor does.
func Allowed(ctx context.Context, c Checker, garageID string, f Feature) bool {
	if c == nil {
		return true
	}

	ok, err := c.HasFeature(ctx, garageID, f)
	if err != nil {
		slog.Warn("feature check failed, allowing", "garage_id", garageID, "feature", f, "error", err)

		return true
	}

	return ok
}

// ReasonNotInPlan is the error reason (HTTP 402) of a request for a feature
// the garage's plan excludes.
const ReasonNotInPlan = "FEATURE_NOT_IN_PLAN"

// NotInPlan is the error of a request for feature f, which the garage's plan
// excludes; its field names the feature.
func NotInPlan(f Feature) *apperror.AppError {
	return apperror.New(apperror.CodeFailedPrecondition, "this feature is not included in your plan").
		WithReason(ReasonNotInPlan).WithField("feature", string(f))
}
