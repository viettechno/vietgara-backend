package middleware

import (
	"context"
	"slices"
	"sync"

	"github.com/viettechno/vietgara-backend/internal/platform/feature"
)

// LicenseMode is what a garage's subscription currently allows.
type LicenseMode int

// LicenseMode values.
const (
	// LicenseFull allows everything (trial, active, or no subscription yet).
	LicenseFull LicenseMode = iota
	// LicenseReadOnly blocks writes (past due, in the grace period).
	LicenseReadOnly
	// LicenseLocked blocks every request (suspended or cancelled).
	LicenseLocked
)

// Messages returned when the license blocks a request.
const (
	msgLicenseLocked   = "subscription suspended: renew your plan in Garage Settings"
	msgLicenseReadOnly = "read-only mode: subscription past due"
)

// License is what a garage's subscription currently allows: the mode and the
// features its plan excludes.
type License struct {
	Mode LicenseMode
	// Excluded are the features the garage's plan does not include.
	Excluded []feature.Feature
}

// Excludes reports whether the plan leaves f out. Core is never excluded.
func (l License) Excludes(f feature.Feature) bool {
	return f != feature.Core && slices.Contains(l.Excluded, f)
}

// LicenseChecker reports a garage's License from its owner's subscription,
// reading the entitlement cache (LLD Section 3.3); implemented by the License
// module.
type LicenseChecker interface {
	License(ctx context.Context, garageID string) (License, error)
}

type licenseKey struct{}

// licenseSource is what the context holds: the licence the interceptor read,
// or, for an RPC that skips the licence check, how to read it on demand.
type licenseSource struct {
	once    sync.Once
	license License
	load    func(ctx context.Context) License
}

func (s *licenseSource) get(ctx context.Context) License {
	if s.load != nil {
		s.once.Do(func() { s.license = s.load(ctx) })
	}

	return s.license
}

// WithLicense returns ctx carrying the garage's License, so a core RPC can ask
// HasFeature without a second cache read.
func WithLicense(ctx context.Context, l License) context.Context {
	return context.WithValue(ctx, licenseKey{}, &licenseSource{license: l})
}

// withLicenseLoader returns ctx that reads the garage's License the first time
// HasFeature asks: for an RPC that skips the licence check (the subscription
// and payment RPCs), whose answers may still hide an excluded feature's data.
func withLicenseLoader(ctx context.Context, checker LicenseChecker, garageID string) context.Context {
	return context.WithValue(ctx, licenseKey{}, &licenseSource{load: func(ctx context.Context) License {
		return garageLicense(ctx, checker, garageID)
	}})
}

// HasFeature reports whether the request's garage may use f: its plan does not
// exclude it. A request without a licence in its context (a support session,
// which sees what the owner sees, or a context outside the interceptor) is not
// restricted; an RPC that skips the licence check has it read on the first
// question.
func HasFeature(ctx context.Context, f feature.Feature) bool {
	s, ok := ctx.Value(licenseKey{}).(*licenseSource)

	return !ok || !s.get(ctx).Excludes(f)
}
