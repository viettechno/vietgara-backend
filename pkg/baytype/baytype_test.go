package baytype_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	commonv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/common/v1"

	"github.com/viettechno/vietgara-backend/pkg/baytype"
)

func TestTypeRoundTrip(t *testing.T) {
	t.Parallel()

	for _, tp := range []baytype.Type{baytype.Lift, baytype.Alignment, baytype.Wash, baytype.PaintBooth, baytype.Inspection} {
		got, ok := baytype.FromProto(tp.ToProto())

		assert.True(t, ok)
		assert.Equal(t, tp, got)
		assert.True(t, tp.IsValid())
	}
}

func TestNoneAndUnknown(t *testing.T) {
	t.Parallel()

	got, ok := baytype.FromProto(commonv1.BayType_BAY_TYPE_UNSPECIFIED)
	assert.True(t, ok)
	assert.Equal(t, baytype.None, got)
	assert.False(t, baytype.None.IsValid())
	assert.Equal(t, commonv1.BayType_BAY_TYPE_UNSPECIFIED, baytype.None.ToProto())

	_, ok = baytype.FromProto(commonv1.BayType(99))
	assert.False(t, ok)

	assert.Equal(t, commonv1.BayType_BAY_TYPE_UNSPECIFIED, baytype.Type("hoist").ToProto())
	assert.False(t, baytype.Type("hoist").IsValid())
}
