package feature_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/platform/feature"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

func TestCatalogue(t *testing.T) {
	t.Parallel()

	for _, f := range feature.Catalogue {
		assert.True(t, f.IsValid(), f)
	}

	assert.False(t, feature.Core.IsValid(), "core is not excludable")
	assert.False(t, feature.Feature("customers").IsValid(), "an old value that became core")
	assert.False(t, feature.Feature("").IsValid())
}

func TestNormalizeAndWithout(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []feature.Feature{feature.Inventory, feature.Reports},
		feature.Normalize([]feature.Feature{feature.Reports, "bogus", feature.Core, feature.Inventory, feature.Reports}))
	assert.Empty(t, feature.Normalize(nil))

	assert.Equal(t, feature.Catalogue, feature.Without(nil), "a plan without exclusions has every feature")
	assert.Equal(t, []feature.Feature{feature.Receivables, feature.Booking}, feature.Without([]feature.Feature{feature.Inventory, feature.Reports}))
	assert.Empty(t, feature.Without(feature.Catalogue))
}

var errDown = errors.New("down")

type checker struct {
	has bool
	err error
}

func (c checker) HasFeature(context.Context, string, feature.Feature) (bool, error) {
	return c.has, c.err
}

func TestAllowedFailsOpen(t *testing.T) {
	t.Parallel()

	ctx := t.Context()

	assert.True(t, feature.Allowed(ctx, nil, "g", feature.Inventory), "no checker")
	assert.True(t, feature.Allowed(ctx, checker{has: true}, "g", feature.Inventory))
	assert.False(t, feature.Allowed(ctx, checker{has: false}, "g", feature.Inventory))
	assert.True(t, feature.Allowed(ctx, checker{err: errDown}, "g", feature.Inventory), "a failed lookup allows")
}

func TestNotInPlan(t *testing.T) {
	t.Parallel()

	err := feature.NotInPlan(feature.Reports)

	assert.Equal(t, "FEATURE_NOT_IN_PLAN", err.ReasonOrDefault())
	assert.Equal(t, apperror.CodeFailedPrecondition, err.Code)
	require.Len(t, err.Details, 1)
	assert.Equal(t, apperror.FieldViolation{Field: "feature", Issue: "reports"}, err.Details[0])
}
