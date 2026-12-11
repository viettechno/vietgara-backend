package repository

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const burstPrefix = "booking:burst:"

// RedisBursts counts public creations and verification e-mails, and remembers
// where the captcha is on, in Redis, so that every instance sees the same numbers
// (LLD 12.6, D22). A count is over a rolling window: a sorted set of the instants
// of the hits of the last window.
type RedisBursts struct {
	client redis.UniversalClient
	now    func() time.Time
}

// NewRedisBursts returns bursts kept in client.
func NewRedisBursts(client redis.UniversalClient) *RedisBursts {
	return &RedisBursts{client: client, now: time.Now}
}

// WithClock sets the clock the windows follow, for tests.
func (b *RedisBursts) WithClock(now func() time.Time) *RedisBursts {
	b.now = now

	return b
}

// Hit counts one hit under key and returns how many fall in the last window,
// this one included.
func (b *RedisBursts) Hit(ctx context.Context, key string, window time.Duration) (int, error) {
	k := burstPrefix + "count:" + key
	now := b.now()

	pipe := b.client.TxPipeline()
	pipe.ZRemRangeByScore(ctx, k, "-inf", strconv.FormatInt(now.Add(-window).UnixNano(), 10))
	pipe.ZAdd(ctx, k, redis.Z{Score: float64(now.UnixNano()), Member: uuid.NewString()})
	count := pipe.ZCard(ctx, k)
	pipe.Expire(ctx, k, window)

	if _, err := pipe.Exec(ctx); err != nil {
		return 0, fmt.Errorf("count booking burst: %w", err)
	}

	return int(count.Val()), nil
}

// Set turns the flag of key on for ttl.
func (b *RedisBursts) Set(ctx context.Context, key string, ttl time.Duration) error {
	if err := b.client.Set(ctx, burstPrefix+"flag:"+key, 1, ttl).Err(); err != nil {
		return fmt.Errorf("set booking captcha flag: %w", err)
	}

	return nil
}

// Has reports whether the flag of key is on.
func (b *RedisBursts) Has(ctx context.Context, key string) (bool, error) {
	n, err := b.client.Exists(ctx, burstPrefix+"flag:"+key).Result()
	if err != nil {
		return false, fmt.Errorf("read booking captcha flag: %w", err)
	}

	return n > 0, nil
}

// MemoryBursts is the in-process version, used when no Redis is configured: it
// is right for one instance only.
type MemoryBursts struct {
	mu     sync.Mutex
	now    func() time.Time
	counts map[string]memoryCount
	flags  map[string]time.Time
	// nextSweep is when the keys that nothing counts or flags any more are
	// dropped next.
	nextSweep time.Time
}

type memoryCount struct {
	// hits are the instants of the hits still inside the window, the latest
	// first.
	hits []time.Time
	// window is the one of the latest hit, which says when the key is empty.
	window time.Duration
}

// memorySweepEvery is how often Hit drops the keys whose hits have all expired,
// so that the memory of a long-running process without Redis does not grow with
// every address and booking it ever saw.
const memorySweepEvery = time.Minute

// NewMemoryBursts returns empty in-process bursts; now is the clock (time.Now
// when nil).
func NewMemoryBursts(now func() time.Time) *MemoryBursts {
	if now == nil {
		now = time.Now
	}

	return &MemoryBursts{now: now, counts: map[string]memoryCount{}, flags: map[string]time.Time{}}
}

// Hit counts one hit under key and returns how many fall in the last window,
// this one included.
func (m *MemoryBursts) Hit(_ context.Context, key string, window time.Duration) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.now()
	cutoff := now.Add(-window)

	hits := []time.Time{now}

	for _, h := range m.counts[key].hits {
		if h.After(cutoff) {
			hits = append(hits, h)
		}
	}

	m.counts[key] = memoryCount{hits: hits, window: window}

	m.sweep(now)

	return len(hits), nil
}

// sweep drops the keys with no hit inside its window and the flags that are over,
// at most once every memorySweepEvery. The caller holds the lock.
func (m *MemoryBursts) sweep(now time.Time) {
	if now.Before(m.nextSweep) {
		return
	}

	m.nextSweep = now.Add(memorySweepEvery)

	for key, c := range m.counts {
		if !c.hits[0].After(now.Add(-c.window)) {
			delete(m.counts, key)
		}
	}

	for key, until := range m.flags {
		if !now.Before(until) {
			delete(m.flags, key)
		}
	}
}

// Set turns the flag of key on for ttl.
func (m *MemoryBursts) Set(_ context.Context, key string, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.flags[key] = m.now().Add(ttl)

	return nil
}

// Has reports whether the flag of key is on.
func (m *MemoryBursts) Has(_ context.Context, key string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	until, ok := m.flags[key]
	if ok && !m.now().Before(until) {
		delete(m.flags, key)

		return false, nil
	}

	return ok, nil
}
