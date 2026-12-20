package middleware_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/viettechno/vietgara-backend/internal/middleware"
	"github.com/viettechno/vietgara-backend/internal/mocks"
	"github.com/viettechno/vietgara-backend/internal/platform/access"
	"github.com/viettechno/vietgara-backend/internal/platform/auth"
	platformdb "github.com/viettechno/vietgara-backend/internal/platform/db"
	"github.com/viettechno/vietgara-backend/internal/platform/feature"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

// fakeTx runs fn directly and records the scope.
type fakeTx struct {
	scope platformdb.Scope
	err   error
}

func (f *fakeTx) WithTransaction(ctx context.Context, scope platformdb.Scope, fn func(ctx context.Context) error) error {
	f.scope = scope
	if f.err != nil {
		return f.err
	}

	return fn(ctx)
}

// garagePipeline runs Auth then Garage for a verified caller.
func garagePipeline(t *testing.T, tx middleware.Transactor, reader access.Reader, license middleware.LicenseChecker, policy middleware.Policy, method string) func(req any, h func(ctx context.Context) error) error {
	t.Helper()

	tok := token(t, auth.Identity{UserID: "user-1", EmailVerified: true})
	pols := middleware.Policies{method: policy}
	run := middleware.ChainUnaryInterceptors(middleware.Auth(issuer, pols), middleware.Garage(tx, reader, nil, license, nil))

	return func(req any, h func(ctx context.Context) error) error {
		_, err := run(withToken(context.Background(), tok), req, info(method), func(ctx context.Context, _ any) (any, error) {
			return nil, h(ctx)
		})

		return err
	}
}

func TestGarage_UserScope(t *testing.T) {
	t.Parallel()

	tx := &fakeTx{}
	call := garagePipeline(t, tx, nil, nil, middleware.UserMethod(), methodUser)

	require.NoError(t, call(nil, func(context.Context) error { return nil }))
	assert.Equal(t, platformdb.UserScope("user-1"), tx.scope)

	failing := errMiddlewareHandler
	err := call(nil, func(context.Context) error { return apperror.New(apperror.CodeNotFound, "gone") })
	requireCode(t, err, codes.NotFound, "NOT_FOUND")

	err = call(nil, func(context.Context) error { return failing })
	requireCode(t, err, codes.Internal, "")
}

func TestGarage_RunsAnOptedInRequestAgainOnceWhenItAsksForIt(t *testing.T) {
	t.Parallel()

	deadlock := &pgconn.PgError{Code: "40P01"}

	tests := []struct {
		name     string
		optIn    bool
		failures []error
		wantRuns int
		wantCode codes.Code
	}{
		{name: "asked once", optIn: true, failures: []error{platformdb.ErrRetryTransaction}, wantRuns: 2},
		{name: "deadlock once", optIn: true, failures: []error{deadlock}, wantRuns: 2},
		{name: "serialization failure once", optIn: true, failures: []error{&pgconn.PgError{Code: "40001"}}, wantRuns: 2},
		{name: "asked twice", optIn: true, failures: []error{platformdb.ErrRetryTransaction, platformdb.ErrRetryTransaction}, wantRuns: 2, wantCode: codes.Internal},
		{name: "another error is not run again", optIn: true, failures: []error{errMiddlewareHandler}, wantRuns: 1, wantCode: codes.Internal},
		{name: "an RPC that did not opt in is not run again on a deadlock", failures: []error{deadlock}, wantRuns: 1, wantCode: codes.Internal},
		{name: "an RPC that did not opt in is not run again when asked", failures: []error{platformdb.ErrRetryTransaction}, wantRuns: 1, wantCode: codes.Internal},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			policy := middleware.UserMethod()
			policy.RetryTransaction = tt.optIn

			call := garagePipeline(t, &fakeTx{}, nil, nil, policy, methodUser)

			runs := 0
			err := call(nil, func(context.Context) error {
				runs++

				if runs <= len(tt.failures) {
					return tt.failures[runs-1]
				}

				return nil
			})

			assert.Equal(t, tt.wantRuns, runs)

			if tt.wantCode == codes.OK {
				require.NoError(t, err)

				return
			}

			require.Error(t, err)
			assert.Equal(t, tt.wantCode, status.Code(err))
		})
	}
}

func TestRetrying(t *testing.T) {
	t.Parallel()

	rule := access.Requires(access.BookingRead)
	got := middleware.Retrying(middleware.Policies{
		"garage": middleware.GarageMethod(rule), "user": middleware.UserMethod(), "public": middleware.PublicMethod(),
	})

	assert.True(t, got["garage"].RetryTransaction)
	assert.False(t, got["user"].RetryTransaction)
	assert.False(t, got["public"].RetryTransaction)
}

func TestGarage_PublicSkipsTransaction(t *testing.T) {
	t.Parallel()

	tx := &fakeTx{err: errMiddlewareMustNotRun}
	ran := false
	_, err := middleware.ChainUnaryInterceptors(
		middleware.Auth(issuer, middleware.Policies{methodPublic: middleware.PublicMethod()}),
		middleware.Garage(tx, nil, nil, nil, nil),
	)(context.Background(), nil, info(methodPublic), okHandler(&ran))
	require.NoError(t, err)
	assert.True(t, ran)
}

func TestGarage_Authorization(t *testing.T) {
	t.Parallel()

	rule := middleware.GarageMethod(access.Requires(access.CustomerWrite))
	member := &access.Access{
		GarageID: garageID, UserID: "user-1", OwnerUserID: "owner", Active: true,
		Permissions: []access.Permission{access.CustomerWrite},
	}

	tests := []struct {
		name       string
		req        any
		access     *access.Access
		accessErr  error
		mode       middleware.LicenseMode
		excluded   []feature.Feature
		modeErr    error
		method     string
		policy     *middleware.Policy
		wantCode   codes.Code
		wantReason string
	}{
		{name: "missing garage id", req: nil, wantCode: codes.InvalidArgument, wantReason: "VALIDATION_ERROR"},
		{name: "invalid garage id", req: garageReq{id: "nope"}, wantCode: codes.InvalidArgument, wantReason: "VALIDATION_ERROR"},
		{name: "no membership", req: garageReq{id: garageID}, accessErr: access.ErrNoMembership, wantCode: codes.PermissionDenied, wantReason: middleware.ReasonGarageAccessDenied},
		{name: "access query fails", req: garageReq{id: garageID}, accessErr: errMiddlewareDB, wantCode: codes.Internal},
		{name: "missing permission", req: garageReq{id: garageID}, access: &access.Access{Active: true}, wantCode: codes.PermissionDenied, wantReason: "PERMISSION_DENIED"},
		{name: "owner only", req: garageReq{id: garageID}, access: member, policy: new(middleware.GarageMethod(access.OwnerOnly())), wantCode: codes.PermissionDenied, wantReason: middleware.ReasonOwnerOnly},
		{name: "inactive garage", req: garageReq{id: garageID}, access: &access.Access{Permissions: member.Permissions}, wantCode: codes.FailedPrecondition, wantReason: middleware.ReasonGarageInactive},
		{name: "allowed", req: garageReq{id: garageID}, access: member},
		{name: "locked subscription", req: garageReq{id: garageID}, access: member, mode: middleware.LicenseLocked, wantCode: codes.FailedPrecondition, wantReason: middleware.ReasonSubscriptionSuspended},
		{name: "read-only blocks writes", req: garageReq{id: garageID}, access: member, mode: middleware.LicenseReadOnly, wantCode: codes.PermissionDenied, wantReason: middleware.ReasonSubscriptionReadOnly},
		{name: "read-only allows reads", req: garageReq{id: garageID}, access: member, mode: middleware.LicenseReadOnly, method: methodGarageRO},
		{name: "read-only allows exporting a file", req: garageReq{id: garageID}, access: member, mode: middleware.LicenseReadOnly, method: methodExport},
		{name: "read-only blocks printing, which writes the print log", req: garageReq{id: garageID}, access: member, mode: middleware.LicenseReadOnly, method: methodPrint, wantCode: codes.PermissionDenied, wantReason: middleware.ReasonSubscriptionReadOnly},
		{name: "locked subscription blocks exporting", req: garageReq{id: garageID}, access: member, mode: middleware.LicenseLocked, method: methodExport, wantCode: codes.FailedPrecondition, wantReason: middleware.ReasonSubscriptionSuspended},
		{name: "an excluded feature is refused", req: garageReq{id: garageID}, access: member, excluded: []feature.Feature{feature.Inventory}, policy: inFeature(rule, feature.Inventory), wantCode: codes.FailedPrecondition, wantReason: middleware.ReasonFeatureNotInPlan},
		{name: "an excluded feature is refused for reads too", req: garageReq{id: garageID}, access: member, excluded: []feature.Feature{feature.Reports}, policy: inFeature(rule, feature.Reports), method: methodGarageRO, wantCode: codes.FailedPrecondition, wantReason: middleware.ReasonFeatureNotInPlan},
		{name: "an excluded feature is refused for exports too", req: garageReq{id: garageID}, access: member, excluded: []feature.Feature{feature.Reports}, policy: inFeature(rule, feature.Reports), method: methodExport, wantCode: codes.FailedPrecondition, wantReason: middleware.ReasonFeatureNotInPlan},
		{name: "another excluded feature does not matter", req: garageReq{id: garageID}, access: member, excluded: []feature.Feature{feature.Reports}, policy: inFeature(rule, feature.Inventory)},
		{name: "core is never excluded", req: garageReq{id: garageID}, access: member, excluded: []feature.Feature{feature.Core}, policy: inFeature(rule, feature.Core)},
		{name: "an RPC without a feature is not gated", req: garageReq{id: garageID}, access: member, excluded: []feature.Feature{feature.Inventory}},
		{name: "locked wins over an excluded feature", req: garageReq{id: garageID}, access: member, mode: middleware.LicenseLocked, excluded: []feature.Feature{feature.Inventory}, policy: inFeature(rule, feature.Inventory), wantCode: codes.FailedPrecondition, wantReason: middleware.ReasonSubscriptionSuspended},
		{name: "an excluded feature wins over read-only", req: garageReq{id: garageID}, access: member, mode: middleware.LicenseReadOnly, excluded: []feature.Feature{feature.Inventory}, policy: inFeature(rule, feature.Inventory), wantCode: codes.FailedPrecondition, wantReason: middleware.ReasonFeatureNotInPlan},
		{name: "read-only still blocks a write of an included feature", req: garageReq{id: garageID}, access: member, mode: middleware.LicenseReadOnly, excluded: []feature.Feature{feature.Reports}, policy: inFeature(rule, feature.Inventory), wantCode: codes.PermissionDenied, wantReason: middleware.ReasonSubscriptionReadOnly},
		{name: "permission is checked before the feature", req: garageReq{id: garageID}, access: &access.Access{Active: true}, excluded: []feature.Feature{feature.Inventory}, policy: inFeature(rule, feature.Inventory), wantCode: codes.PermissionDenied, wantReason: "PERMISSION_DENIED"},
		{name: "license failure lets through", req: garageReq{id: garageID}, access: member, modeErr: errMiddlewareCacheDown},
		{name: "license skipped", req: garageReq{id: garageID}, access: member, mode: middleware.LicenseLocked, policy: func() *middleware.Policy {
			p := rule
			p.SkipLicense = true

			return &p
		}()},
		{name: "license skipped also skips the feature", req: garageReq{id: garageID}, access: member, excluded: []feature.Feature{feature.Inventory}, policy: func() *middleware.Policy {
			p := inFeature(rule, feature.Inventory)
			p.SkipLicense = true

			return p
		}()},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			reader := mocks.NewMockAccessReader(t)
			if tt.access != nil || tt.accessErr != nil {
				reader.EXPECT().GarageAccess(mock.Anything, garageID, "user-1").Return(tt.access, tt.accessErr)
			}

			checker := mocks.NewMockLicenseChecker(t)

			policy := rule
			if tt.policy != nil {
				policy = *tt.policy
			}

			if tt.access != nil && tt.access.Check(*policy.Garage) == nil && !policy.SkipLicense {
				checker.EXPECT().License(mock.Anything, garageID).Return(middleware.License{Mode: tt.mode, Excluded: tt.excluded}, tt.modeErr)
			}

			method := methodGarage
			if tt.method != "" {
				method = tt.method
			}

			tx := &fakeTx{}

			var gotAccess *access.Access

			err := garagePipeline(t, tx, reader, checker, policy, method)(tt.req, func(ctx context.Context) error {
				gotAccess, _ = access.FromContext(ctx)

				return nil
			})

			if tt.wantCode != codes.OK {
				requireCode(t, err, tt.wantCode, tt.wantReason)

				return
			}

			require.NoError(t, err)
			assert.Same(t, tt.access, gotAccess)
			assert.Equal(t, platformdb.Scope{GarageID: garageID, UserID: "user-1"}, tx.scope)
		})
	}
}

// inFeature is rule declared in feature f.
func inFeature(rule middleware.Policy, f feature.Feature) *middleware.Policy {
	p := rule.In(f)

	return &p
}

// The licence the interceptor read is in the request's context, so a core RPC
// can ask for a feature without a second cache read.
func TestGarage_PutsTheLicenseInTheContext(t *testing.T) {
	t.Parallel()

	reader := mocks.NewMockAccessReader(t)
	reader.EXPECT().GarageAccess(mock.Anything, garageID, "user-1").Return(&access.Access{Owner: true}, nil)

	checker := mocks.NewMockLicenseChecker(t)
	checker.EXPECT().License(mock.Anything, garageID).Return(middleware.License{Excluded: []feature.Feature{feature.Inventory}}, nil)

	var inventory, reports bool

	err := garagePipeline(t, &fakeTx{}, reader, checker, middleware.GarageMethod(access.Member()).In(feature.Core), methodGarage)(
		garageReq{id: garageID}, func(ctx context.Context) error {
			inventory, reports = middleware.HasFeature(ctx, feature.Inventory), middleware.HasFeature(ctx, feature.Reports)

			return nil
		})
	require.NoError(t, err)
	assert.False(t, inventory)
	assert.True(t, reports)

	assert.True(t, middleware.HasFeature(context.Background(), feature.Inventory), "no licence in the context: not restricted")
}

// An RPC that skips the licence check still answers with the garage's plan in
// mind: the licence is read on the first HasFeature, once, and not at all when
// nobody asks.
func TestGarage_SkippedLicenseIsReadOnDemand(t *testing.T) {
	t.Parallel()

	policy := middleware.GarageMethod(access.Member())
	policy.SkipLicense = true

	run := func(t *testing.T, asks int) {
		t.Helper()

		reader := mocks.NewMockAccessReader(t)
		reader.EXPECT().GarageAccess(mock.Anything, garageID, "user-1").Return(&access.Access{Owner: true}, nil)

		checker := mocks.NewMockLicenseChecker(t)
		if asks > 0 {
			checker.EXPECT().License(mock.Anything, garageID).Return(middleware.License{Excluded: []feature.Feature{feature.Inventory}}, nil).Once()
		}

		var got []bool

		err := garagePipeline(t, &fakeTx{}, reader, checker, policy, methodGarage)(garageReq{id: garageID}, func(ctx context.Context) error {
			for range asks {
				got = append(got, middleware.HasFeature(ctx, feature.Inventory))
			}

			return nil
		})
		require.NoError(t, err)

		for _, ok := range got {
			assert.False(t, ok)
		}
	}

	t.Run("nobody asks", func(t *testing.T) { t.Parallel(); run(t, 0) })
	t.Run("asked twice, read once", func(t *testing.T) { t.Parallel(); run(t, 2) })
}

func TestGarage_NilLicenseChecker(t *testing.T) {
	t.Parallel()

	reader := mocks.NewMockAccessReader(t)
	reader.EXPECT().GarageAccess(mock.Anything, garageID, "user-1").Return(&access.Access{Owner: true}, nil)

	err := garagePipeline(t, &fakeTx{}, reader, nil, middleware.GarageMethod(access.Member()), methodGarage)(
		garageReq{id: garageID}, func(context.Context) error { return nil })
	require.NoError(t, err)
}

//go:fix inline

type fakePlatform struct {
	access *access.PlatformAccess
	err    error
	asked  string
}

func (f *fakePlatform) PlatformAccess(_ context.Context, userID string) (*access.PlatformAccess, error) {
	f.asked = userID

	return f.access, f.err
}

func TestGarage_PlatformPermission(t *testing.T) {
	t.Parallel()

	const method = "/test.v1.Svc/PlatformThing"

	run := func(reader access.PlatformReader, required access.PlatformPermission) (ran bool, got *access.PlatformAccess, err error) {
		tok := token(t, auth.Identity{UserID: "user-1", EmailVerified: true})
		pols := middleware.Policies{method: middleware.PlatformMethod(required)}
		chain := middleware.ChainUnaryInterceptors(middleware.Auth(issuer, pols), middleware.Garage(&fakeTx{}, nil, reader, nil, nil))

		_, err = chain(withToken(context.Background(), tok), nil, info(method), func(ctx context.Context, _ any) (any, error) {
			ran = true
			got, _ = access.PlatformFromContext(ctx)

			return nil, nil
		})

		return ran, got, err
	}

	staff := &fakePlatform{access: &access.PlatformAccess{UserID: "user-1", Permissions: []access.PlatformPermission{access.PlatformSubscriptionRead}}}

	ran, got, err := run(staff, access.PlatformSubscriptionRead)
	require.NoError(t, err)
	assert.True(t, ran)
	assert.Equal(t, "user-1", staff.asked, "the user comes from the token, the permissions from the database")
	assert.Same(t, staff.access, got, "the handler can read the caller's platform access")

	ran, _, err = run(staff, access.PlatformSubscriptionWrite)
	requireCode(t, err, codes.PermissionDenied, middleware.ReasonPlatformDenied)
	assert.False(t, ran, "the handler does not run without the permission")

	admin := &fakePlatform{access: &access.PlatformAccess{UserID: "user-1", Admin: true}}
	ran, _, err = run(admin, access.PlatformPlanWrite)
	require.NoError(t, err)
	assert.True(t, ran, "a Platform Admin passes every check")

	_, _, err = run(&fakePlatform{err: errMiddlewareHandler}, access.PlatformPlanRead)
	requireCode(t, err, codes.Internal, "")
}
