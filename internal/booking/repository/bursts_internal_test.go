package repository

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The memory bursts must not keep a key for ever once its hits are all out of the
// window: a process without Redis would grow with every address and booking seen.
func TestMemoryBurstsForgetKeysWhoseHitsExpired(t *testing.T) {
	t.Parallel()

	clock := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	b := NewMemoryBursts(func() time.Time { return clock })

	for _, key := range []string{"ip:a", "ip:b", "codes-booking:c"} {
		_, err := b.Hit(t.Context(), key, 10*time.Minute)
		require.NoError(t, err)
	}

	// A flag that is over goes with them.
	require.NoError(t, b.Set(t.Context(), "captcha:a", time.Minute))

	assert.Len(t, b.counts, 3)

	// Within the sweep interval nothing is dropped, expired or not.
	clock = clock.Add(30 * time.Second)

	_, err := b.Hit(t.Context(), "ip:d", time.Hour)
	require.NoError(t, err)
	assert.Len(t, b.counts, 4)

	// Past the windows of the first three and the interval, a hit sweeps them; the
	// key hit now, and the one still inside its hour, stay.
	clock = clock.Add(20 * time.Minute)

	_, err = b.Hit(t.Context(), "ip:e", time.Hour)
	require.NoError(t, err)

	assert.ElementsMatch(t, []string{"ip:d", "ip:e"}, keysOf(b.counts))
	assert.Empty(t, b.flags)
}

// A key whose only hit was given back holds nothing: the sweep must not trip on
// it and the next count starts from zero.
func TestMemoryBurstsForgetAKeyWhoseLastHitWasReleased(t *testing.T) {
	t.Parallel()

	clock := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	b := NewMemoryBursts(func() time.Time { return clock })

	token, ok, err := b.TryHit(t.Context(), "codes:a", time.Hour, 1)
	require.NoError(t, err)
	require.True(t, ok)

	require.NoError(t, b.Release(t.Context(), "codes:a", token))
	assert.Empty(t, b.counts)

	clock = clock.Add(2 * memorySweepEvery)

	n, err := b.Hit(t.Context(), "codes:a", time.Hour)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
}

func keysOf[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}

	return out
}
