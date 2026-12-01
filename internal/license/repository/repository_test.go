package repository_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/license/domain"
	"github.com/viettechno/vietgara-backend/internal/license/repository"
	"github.com/viettechno/vietgara-backend/internal/license/usecase"
	"github.com/viettechno/vietgara-backend/internal/platform/db/dbtest"
)

var (
	errBoom = errors.New("boom")
	now     = time.Date(2026, 9, 25, 9, 0, 0, 0, time.UTC)
)

func planRow() []any {
	return []any{"p-1", "pro", "Pro", "", int64(599000), "VND", "monthly", 2, 20, 100, []string{"repair_order", "quote"}, nil, []string{"inventory", "reports"}, true, true, 20, now, now}
}

func subRow() []any {
	return append([]any{"s-1", "user-1", "p-1", "trial", now, now, now, nil, true, nil, int64(0), int64(0), now, now}, planRow()...)
}

func TestPlanRepository(t *testing.T) {
	t.Parallel()

	repo := repository.NewPostgresPlanRepository(nil)
	plan := &domain.Plan{
		Code: "x", ExcludedFeatures: []domain.Feature{domain.FeatureReports}, CountedKinds: []domain.TransactionKind{domain.TransactionRepairOrder},
	}

	tx := dbtest.New(t).
		ExpectQuery("p.is_public AND p.is_active", dbtest.NewRows(planRow()), nil).
		ExpectQuery("FROM plans p  ORDER", nil, errBoom).
		ExpectQuery("FROM plans p  ORDER", dbtest.NewRows([]any{1}), nil).
		ExpectQueryRow("p.id = $1", dbtest.ErrRow(pgx.ErrNoRows)).
		ExpectQueryRow("p.code = $1", dbtest.ErrRow(errBoom)).
		ExpectQueryRow("INSERT INTO plans", dbtest.Row("p-2", now, now)).WithArgs(func(args []any) {
		assert.Equal(t, []string{"repair_order"}, args[9])
		assert.Equal(t, []string{"reports"}, args[11])
	}).
		ExpectQueryRow("INSERT INTO plans", dbtest.ErrRow(dbtest.UniqueViolation("plans_code_key"))).
		ExpectQueryRow("UPDATE plans", dbtest.Row(now)).
		ExpectQueryRow("UPDATE plans", dbtest.ErrRow(pgx.ErrNoRows))
	ctx := tx.Context(t.Context())

	plans, err := repo.ListPublic(ctx)
	require.NoError(t, err)
	require.Len(t, plans, 1)
	assert.Equal(t, []domain.Feature{domain.FeatureInventory, domain.FeatureReports}, plans[0].ExcludedFeatures)
	assert.Equal(t, domain.BillingCycleMonthly, plans[0].BillingCycle)
	assert.Equal(t, []domain.TransactionKind{domain.TransactionRepairOrder, domain.TransactionQuote}, plans[0].CountedKinds)
	assert.Zero(t, plans[0].TrialDays)

	_, err = repo.ListAll(ctx)
	require.ErrorIs(t, err, errBoom)
	_, err = repo.ListAll(ctx)
	require.Error(t, err)

	_, err = repo.FindByID(ctx, "p")
	require.ErrorIs(t, err, domain.ErrPlanNotFound)
	_, err = repo.FindByCode(ctx, "p")
	require.ErrorIs(t, err, errBoom)

	require.NoError(t, repo.Create(ctx, plan))
	require.ErrorIs(t, repo.Create(ctx, plan), domain.ErrPlanCodeTaken)
	require.NoError(t, repo.Update(ctx, plan))
	require.ErrorIs(t, repo.Update(ctx, plan), domain.ErrPlanNotFound)
}

func TestSubscriptionRepository(t *testing.T) {
	t.Parallel()

	repo := repository.NewPostgresRepository(nil)
	sub := &domain.Subscription{UserID: "user-1", PlanID: "p-1", Status: domain.StatusTrial}

	tx := dbtest.New(t).
		ExpectQueryRow("ON CONFLICT (user_id) DO NOTHING", dbtest.Row("s-1", now, now)).
		ExpectQueryRow("ON CONFLICT (user_id) DO NOTHING", dbtest.ErrRow(pgx.ErrNoRows)).
		ExpectQueryRow("ON CONFLICT (user_id) DO NOTHING", dbtest.ErrRow(errBoom)).
		ExpectQueryRow("s.user_id = $1", dbtest.Row(subRow()...)).
		ExpectQueryRow("FOR UPDATE OF s", dbtest.ErrRow(pgx.ErrNoRows)).
		ExpectQueryRow("s.id = $1 FOR UPDATE", dbtest.ErrRow(errBoom)).
		ExpectQueryRow("UPDATE subscriptions", dbtest.Row(now)).
		ExpectQuery("current_period_end < $1", dbtest.NewRows([]any{"user-1"}), nil).
		ExpectQuery("current_period_end < $1", nil, errBoom).
		ExpectQuery("current_period_end < $1", dbtest.NewRows([]any{"a", "b"}), nil)
	ctx := tx.Context(t.Context())

	inserted, err := repo.CreateIfAbsent(ctx, sub)
	require.NoError(t, err)
	assert.True(t, inserted)
	inserted, err = repo.CreateIfAbsent(ctx, sub)
	require.NoError(t, err)
	assert.False(t, inserted)

	_, err = repo.CreateIfAbsent(ctx, sub)
	require.ErrorIs(t, err, errBoom)

	got, err := repo.FindByUserID(ctx, "user-1")
	require.NoError(t, err)
	assert.Equal(t, domain.StatusTrial, got.Status)
	assert.Equal(t, "pro", got.Plan.Code)

	_, err = repo.LockByUserID(ctx, "user-1")
	require.ErrorIs(t, err, domain.ErrSubscriptionNotFound)
	_, err = repo.LockByID(ctx, "s-1")
	require.ErrorIs(t, err, errBoom)

	require.NoError(t, repo.Update(ctx, got))

	ids, err := repo.ListUserIDsDueBefore(ctx, now)
	require.NoError(t, err)
	assert.Equal(t, []string{"user-1"}, ids)

	_, err = repo.ListUserIDsDueBefore(ctx, now)
	require.ErrorIs(t, err, errBoom)
	_, err = repo.ListUserIDsDueBefore(ctx, now)
	require.Error(t, err)
}

func TestSearch(t *testing.T) {
	t.Parallel()

	repo := repository.NewPostgresRepository(nil)

	tx := dbtest.New(t).
		ExpectQueryRow("SELECT count(*)", dbtest.Row(1)).WithArgs(func(args []any) {
		assert.Equal(t, "%owner%", args[0])
		assert.Equal(t, "active", args[1])
	}).
		ExpectQuery("LIMIT $3 OFFSET $4", dbtest.NewRows(append(subRow(), "owner@example.com", "Minh")), nil).WithArgs(func(args []any) {
		assert.Equal(t, 10, args[2])
		assert.Equal(t, 10, args[3])
	}).
		ExpectQueryRow("SELECT count(*)", dbtest.ErrRow(errBoom)).
		ExpectQueryRow("SELECT count(*)", dbtest.Row(1)).
		ExpectQuery("LIMIT $3 OFFSET $4", nil, errBoom).
		ExpectQueryRow("SELECT count(*)", dbtest.Row(1)).
		ExpectQuery("LIMIT $3 OFFSET $4", dbtest.NewRows([]any{1}), nil)
	ctx := tx.Context(t.Context())

	page, err := repo.Search(ctx, usecase.SubscriptionFilter{Query: " Owner ", Status: domain.StatusActive, Page: 2, PageSize: 10})
	require.NoError(t, err)
	assert.Equal(t, 1, page.Total)
	require.Len(t, page.Items, 1)
	assert.Equal(t, "owner@example.com", page.Items[0].Email)

	for range 3 {
		_, err = repo.Search(ctx, usecase.SubscriptionFilter{Page: 1, PageSize: 10})
		require.Error(t, err)
	}
}

func TestCachesAndCounters(t *testing.T) {
	t.Parallel()

	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	t.Cleanup(func() { _ = client.Close() })

	ctx := t.Context()
	e := &domain.Entitlements{UserID: "user-1", Status: domain.StatusActive, PlanCode: "pro", ExcludedFeatures: []domain.Feature{domain.FeatureReports}}

	redisCache := repository.NewRedisEntitlementCache(client, time.Minute)
	memoryCache := repository.NewMemoryEntitlementCache(time.Minute)

	for _, c := range []struct {
		get func(string) (*domain.Entitlements, error)
		set func(*domain.Entitlements) error
		del func(string) error
	}{
		{func(id string) (*domain.Entitlements, error) { return redisCache.Get(ctx, id) }, func(e *domain.Entitlements) error { return redisCache.Set(ctx, e) }, func(id string) error { return redisCache.Delete(ctx, id) }},
		{func(id string) (*domain.Entitlements, error) { return memoryCache.Get(ctx, id) }, func(e *domain.Entitlements) error { return memoryCache.Set(ctx, e) }, func(id string) error { return memoryCache.Delete(ctx, id) }},
	} {
		got, err := c.get("user-1")
		require.NoError(t, err)
		assert.Nil(t, got)

		require.NoError(t, c.set(e))
		got, err = c.get("user-1")
		require.NoError(t, err)
		assert.Equal(t, e.ExcludedFeatures, got.ExcludedFeatures)

		require.NoError(t, c.del("user-1"))
		got, err = c.get("user-1")
		require.NoError(t, err)
		assert.Nil(t, got)
	}

	// The key carries the version of the cached shape (v2: excluded features),
	// so an entry of an older build is never decoded into this one.
	assert.Equal(t, "license:entitlement:v2:user-1", repository.CacheKey("user-1"))

	require.NoError(t, client.Set(ctx, repository.CacheKey("bad"), "not json", 0).Err())
	_, err := redisCache.Get(ctx, "bad")
	require.Error(t, err)

	down := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1, DialTimeout: 50 * time.Millisecond})

	t.Cleanup(func() { _ = down.Close() })

	_, err = repository.NewRedisEntitlementCache(down, time.Minute).Get(ctx, "x")
	require.Error(t, err)

	redisCounter := repository.NewRedisTransactionCounter(client)
	memoryCounter := repository.NewMemoryTransactionCounter()

	for _, c := range []interface {
		TryIncrement(ctx context.Context, userID, day string, limit int) (bool, error)
		Get(ctx context.Context, userID, day string) (int, error)
	}{redisCounter, memoryCounter} {
		n, err := c.Get(ctx, "user", "20260925")
		require.NoError(t, err)
		assert.Zero(t, n)

		for range 2 {
			counted, err := c.TryIncrement(ctx, "user", "20260925", 2)
			require.NoError(t, err)
			assert.True(t, counted)
		}

		counted, err := c.TryIncrement(ctx, "user", "20260925", 2)
		require.NoError(t, err)
		assert.False(t, counted, "at the limit nothing is counted")

		n, err = c.Get(ctx, "user", "20260925")
		require.NoError(t, err)
		assert.Equal(t, 2, n, "a refused try leaves the count as it was")
	}

	assert.Positive(t, mr.TTL("license:transactions:user:20260925"), "the key expires")

	_, err = repository.NewRedisTransactionCounter(down).TryIncrement(ctx, "a", "d", 1)
	require.Error(t, err)
	require.Error(t, repository.NewRedisTransactionCounter(down).Decrement(ctx, "a", "d"))
}

// Decrement gives one back, never goes below zero and does not create a key.
func TestTransactionCounterDecrement(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	t.Cleanup(func() { _ = client.Close() })

	for name, c := range map[string]interface {
		TryIncrement(ctx context.Context, userID, day string, limit int) (bool, error)
		Decrement(ctx context.Context, userID, day string) error
		Get(ctx context.Context, userID, day string) (int, error)
	}{
		"redis":  repository.NewRedisTransactionCounter(client),
		"memory": repository.NewMemoryTransactionCounter(),
	} {
		require.NoError(t, c.Decrement(ctx, "user", "20260925"), name)

		n, err := c.Get(ctx, "user", "20260925")
		require.NoError(t, err)
		assert.Zero(t, n, name+": nothing to give back")
		assert.Empty(t, mr.Keys(), name+": a missing key is not created")

		for range 3 {
			_, err = c.TryIncrement(ctx, "user", "20260925", 10)
			require.NoError(t, err)
		}

		require.NoError(t, c.Decrement(ctx, "user", "20260925"), name)

		n, err = c.Get(ctx, "user", "20260925")
		require.NoError(t, err)
		assert.Equal(t, 2, n, name)

		mr.FlushAll()
	}
}

// Parallel requests never count past the limit.
func TestTransactionCounterTryIncrementIsAtomic(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	t.Cleanup(func() { _ = client.Close() })

	for name, c := range map[string]interface {
		TryIncrement(ctx context.Context, userID, day string, limit int) (bool, error)
		Get(ctx context.Context, userID, day string) (int, error)
	}{
		"redis":  repository.NewRedisTransactionCounter(client),
		"memory": repository.NewMemoryTransactionCounter(),
	} {
		var (
			wg      sync.WaitGroup
			counted atomic.Int32
		)

		for range 40 {
			wg.Go(func() {
				if ok, err := c.TryIncrement(ctx, "user", "20260925", 10); err == nil && ok {
					counted.Add(1)
				}
			})
		}

		wg.Wait()

		n, err := c.Get(ctx, "user", "20260925")
		require.NoError(t, err)
		assert.EqualValues(t, 10, counted.Load(), name)
		assert.Equal(t, 10, n, name)
	}
}
