package middleware_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	"github.com/viettechno/vietgara-backend/internal/middleware"
	"github.com/viettechno/vietgara-backend/internal/platform/access"
	"github.com/viettechno/vietgara-backend/internal/platform/feature"
)

func TestChainUnaryInterceptors(t *testing.T) {
	t.Parallel()

	var order []string

	mark := func(name string) grpc.UnaryServerInterceptor {
		return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
			order = append(order, name)

			return next(ctx, req)
		}
	}

	resp, err := middleware.ChainUnaryInterceptors(mark("a"), mark("b"))(context.Background(), nil, info(methodPublic),
		func(context.Context, any) (any, error) {
			order = append(order, "handler")

			return "done", nil
		})
	require.NoError(t, err)
	assert.Equal(t, "done", resp)
	assert.Equal(t, []string{"a", "b", "handler"}, order)
}

func TestPolicyBuilders(t *testing.T) {
	t.Parallel()

	assert.True(t, middleware.PublicMethod().Public)
	assert.True(t, middleware.UnverifiedMethod().AllowUnverified)
	assert.Equal(t, access.PlatformPlanWrite, middleware.PlatformMethod(access.PlatformPlanWrite).Platform)
	assert.Equal(t, middleware.Policy{}, middleware.UserMethod())

	p := middleware.GarageMethod(access.Requires(access.CustomerRead))
	require.NotNil(t, p.Garage)
	assert.Equal(t, access.CustomerRead, p.Garage.Permission)

	merged := middleware.Merge(middleware.Policies{"a": middleware.PublicMethod()}, middleware.Policies{"b": middleware.PlatformMethod(access.PlatformPlanRead)})
	assert.Len(t, merged, 2)
}

func TestPlatformMethodNeedsAPermission(t *testing.T) {
	t.Parallel()

	assert.Panics(t, func() { middleware.PlatformMethod("") })
}

func TestInFeature(t *testing.T) {
	t.Parallel()

	rule := access.Requires(access.CustomerRead)
	table := middleware.Policies{
		"/x.v1.Svc/Get":      middleware.GarageMethod(rule),
		"/x.v1.Svc/Reports":  middleware.GarageMethod(rule).In(feature.Reports),
		"/x.v1.Svc/Public":   middleware.PublicMethod(),
		"/x.v1.Svc/Me":       middleware.UserMethod(),
		"/x.v1.Svc/Platform": middleware.PlatformMethod(access.PlatformPlanRead),
	}

	got := middleware.InFeature(feature.Inventory, table)

	assert.Equal(t, feature.Inventory, got["/x.v1.Svc/Get"].Feature, "a garage-scoped policy without a feature takes it")
	assert.Equal(t, feature.Reports, got["/x.v1.Svc/Reports"].Feature, "an explicit feature is never overridden")
	assert.Equal(t, feature.Inventory, got["/x.v1.Svc/Public"].Feature, "a public policy takes it too")
	assert.Empty(t, got["/x.v1.Svc/Me"].Feature, "user policies are left alone")
	assert.Empty(t, got["/x.v1.Svc/Platform"].Feature, "platform policies are left alone")
	assert.Empty(t, table["/x.v1.Svc/Get"].Feature, "the table given is not changed")
}
