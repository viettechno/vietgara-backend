// Package middleware provides the gRPC interceptors every VietGara request
// passes through -- the REST API reaches the same handlers through
// grpc-gateway, so these checks cover both protocols:
//
//	Auth -> EmailVerified -> Garage (tx + garage or platform access + license)
//
// What each RPC requires is declared once in a Policy table assembled from
// every module (see each module's handler.Policies).
//
// See: LLD Section 6 (RBAC + RLS Middleware), Security Architecture Section 3.
package middleware

import (
	"context"
	"maps"
	"path"
	"slices"
	"strings"

	"google.golang.org/grpc"

	"github.com/viettechno/vietgara-backend/internal/platform/access"
	"github.com/viettechno/vietgara-backend/internal/platform/feature"
)

// Policy is what one RPC requires from its caller.
type Policy struct {
	// Public RPCs need no access token (sign-in, password reset).
	Public bool
	// AllowUnverified lets users whose e-mail is not verified yet call
	// the RPC (profile, e-mail verification, plans).
	AllowUnverified bool
	// Platform is the platform permission the RPC requires (FR-IAM-10); a
	// Platform Admin holds them all. It is read from the database in the
	// request's transaction, not from the token, so removing a user from a
	// platform staff group applies at once (ADR-007).
	Platform access.PlatformPermission
	// Garage is checked against the request's garage_id; nil for RPCs
	// that are not garage-scoped.
	Garage *access.Rule
	// SkipLicense exempts a garage-scoped RPC from subscription
	// enforcement and from the feature check (it must stay reachable to
	// renew).
	SkipLicense bool
	// Feature is the plan feature the RPC belongs to, or feature.Core when no
	// plan can exclude it (Release 12.1). Every garage-scoped and every public
	// RPC declares one; a garage whose plan excludes it is answered
	// FEATURE_NOT_IN_PLAN.
	Feature feature.Feature
	// Idempotent RPCs require an Idempotency-Key and replay the first
	// response for a repeated key (see Idempotency). Garage-scoped only.
	Idempotent bool
	// RetryTransaction runs a garage-scoped RPC once more, in a new transaction,
	// when its first run asks for it (platformdb.ErrRetryTransaction) or loses a
	// deadlock or a serialization failure. Only an RPC whose handler does nothing
	// outside the transaction opts in: a retry repeats whatever it did.
	RetryTransaction bool
}

// Policies maps full gRPC method names to their Policy.
type Policies map[string]Policy

// InFeature returns table with feature f declared on every garage-scoped or
// public policy that names none; an explicit feature is kept, and user and
// platform policies are left alone.
func InFeature(f feature.Feature, table Policies) Policies {
	out := make(Policies, len(table))

	for method, p := range table {
		if p.Feature == "" && (p.Garage != nil || p.Public) {
			p.Feature = f
		}

		out[method] = p
	}

	return out
}

// Retrying returns table with RetryTransaction set on every garage-scoped policy.
func Retrying(table Policies) Policies {
	out := make(Policies, len(table))

	for method, p := range table {
		p.RetryTransaction = p.Garage != nil

		out[method] = p
	}

	return out
}

// Merge returns the union of several policy tables.
func Merge(tables ...Policies) Policies {
	merged := Policies{}

	for _, t := range tables {
		maps.Copy(merged, t)
	}

	return merged
}

// PublicMethod needs no access token.
func PublicMethod() Policy { return Policy{Public: true} }

// UserMethod needs a verified user and no garage.
func UserMethod() Policy { return Policy{} }

// UnverifiedMethod needs any signed-in user.
func UnverifiedMethod() Policy { return Policy{AllowUnverified: true} }

// PlatformMethod needs the platform permission p.
func PlatformMethod(p access.PlatformPermission) Policy {
	if p == "" {
		// An empty permission would mean "no platform check": fail at start-up.
		panic("middleware: PlatformMethod needs a permission")
	}

	return Policy{Platform: p}
}

// GarageMethod needs rule in the request's garage.
func GarageMethod(rule access.Rule) Policy { return Policy{Garage: &rule} }

// In returns p belonging to feature f, for a table whose RPCs are not all of
// one feature.
func (p Policy) In(f feature.Feature) Policy {
	p.Feature = f

	return p
}

// IdempotentGarageMethod is GarageMethod for a creation with financial
// impact, which must be sent with an Idempotency-Key.
func IdempotentGarageMethod(rule access.Rule) Policy {
	return Policy{Garage: &rule, Idempotent: true}
}

// ChainUnaryInterceptors composes multiple interceptors into one, applied
// in the given order (first argument runs outermost).
func ChainUnaryInterceptors(interceptors ...grpc.UnaryServerInterceptor) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		chain := handler

		for _, interceptor := range slices.Backward(interceptors) {
			next := chain
			chain = func(ctx context.Context, req any) (any, error) {
				return interceptor(ctx, req, info, next)
			}
		}

		return chain(ctx, req)
	}
}

// isReadMethod reports whether an RPC only reads: Get*, List* and Lookup*.
func isReadMethod(fullMethod string) bool {
	name := path.Base(fullMethod)

	return strings.HasPrefix(name, "Get") || strings.HasPrefix(name, "List") || strings.HasPrefix(name, "Lookup")
}

// isFileReadMethod reports whether an RPC only hands out a file of data the
// caller can already read: Export* (PDFs and Excel reports) and Download*
// (import templates). Print* is not one: it writes the print log.
func isFileReadMethod(fullMethod string) bool {
	name := path.Base(fullMethod)

	return strings.HasPrefix(name, "Export") || strings.HasPrefix(name, "Download")
}

// allowedWhenReadOnly reports whether an RPC may run while the owner's
// subscription is past due: everything that reads, files included ("read
// everything, create nothing", Business Procedures P2). A support session
// uses isReadMethod alone, so it still cannot export.
func allowedWhenReadOnly(fullMethod string) bool {
	return isReadMethod(fullMethod) || isFileReadMethod(fullMethod)
}
