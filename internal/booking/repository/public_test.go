package repository_test

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/internal/booking/repository"
	"github.com/viettechno/vietgara-backend/internal/platform/db/dbtest"
)

const goodUUID = "11111111-1111-1111-1111-111111111111"

var hash = []byte{1, 2, 3}

func TestLocksAndCounts(t *testing.T) {
	t.Parallel()

	tx := dbtest.New(t).ExpectExec("pg_advisory_xact_lock", dbtest.Tag(1), nil).WithArgs(func(args []any) {
		require.Equal(t, []any{"booking-contact:010203"}, args)
	})
	require.NoError(t, repo().LockContact(tx.Context(t.Context()), hash))

	tx = dbtest.New(t).ExpectExec("pg_advisory_xact_lock", dbtest.Tag(0), errBoom)
	require.ErrorIs(t, repo().LockContact(tx.Context(t.Context()), hash), errBoom)

	tx = dbtest.New(t).ExpectQueryRow("pg_try_advisory_xact_lock", dbtest.Row(true)).WithArgs(func(args []any) {
		require.Equal(t, []any{"booking-job:purge"}, args)
	})
	ok, err := repo().TryLockJob(tx.Context(t.Context()), "purge")
	require.NoError(t, err)
	assert.True(t, ok)

	tx = dbtest.New(t).ExpectQueryRow("pg_try_advisory_xact_lock", dbtest.ErrRow(errBoom))
	_, err = repo().TryLockJob(tx.Context(t.Context()), "purge")
	require.ErrorIs(t, err, errBoom)

	tx = dbtest.New(t).ExpectQueryRow("FROM bookings", dbtest.Row(2)).WithArgs(func(args []any) {
		require.Equal(t, []any{garageID, hash, now, (*string)(nil)}, args, "no booking is left out of the count at create")
	})
	n, err := repo().CountOpen(tx.Context(t.Context()), garageID, hash, "", now)
	require.NoError(t, err)
	assert.Equal(t, 2, n)

	tx = dbtest.New(t).ExpectQueryRow("FROM bookings", dbtest.Row(1)).WithArgs(func(args []any) {
		require.Equal(t, new(bookingID), args[3], "at verify the booking itself is left out")
	})
	_, err = repo().CountOpen(tx.Context(t.Context()), garageID, hash, bookingID, now)
	require.NoError(t, err)

	tx = dbtest.New(t).ExpectQueryRow("FROM bookings", dbtest.ErrRow(errBoom))
	_, err = repo().CountOpen(tx.Context(t.Context()), garageID, hash, "", now)
	require.ErrorIs(t, err, errBoom)

	tx = dbtest.New(t).ExpectQueryRow("count_open_bookings_by_contact", dbtest.Row(4)).WithArgs(func(args []any) {
		require.Equal(t, []any{hash, (*string)(nil), now}, args)
	})
	n, err = repo().CountOpenPlatform(tx.Context(t.Context()), hash, "", now)
	require.NoError(t, err)
	assert.Equal(t, 4, n)

	tx = dbtest.New(t).ExpectQueryRow("count_open_bookings_by_contact", dbtest.ErrRow(errBoom))
	_, err = repo().CountOpenPlatform(tx.Context(t.Context()), hash, bookingID, now)
	require.ErrorIs(t, err, errBoom)

	tx = dbtest.New(t).ExpectQueryRow("status = 'no_show'", dbtest.Row(2))
	n, err = repo().CountNoShows(tx.Context(t.Context()), garageID, hash)
	require.NoError(t, err)
	assert.Equal(t, 2, n)

	tx = dbtest.New(t).ExpectQueryRow("status = 'no_show'", dbtest.ErrRow(errBoom))
	_, err = repo().CountNoShows(tx.Context(t.Context()), garageID, hash)
	require.ErrorIs(t, err, errBoom)
}

func TestLookupsThroughTheDefinerFunctions(t *testing.T) {
	t.Parallel()

	tx := dbtest.New(t).ExpectQueryRow("find_booking_garage_by_slug", dbtest.Row(new(garageID)))
	id, err := repo().FindGarageBySlug(tx.Context(t.Context()), "qa-gara")
	require.NoError(t, err)
	assert.Equal(t, garageID, id)

	tx = dbtest.New(t).ExpectQueryRow("find_booking_garage_by_slug", dbtest.Row((*string)(nil)))
	_, err = repo().FindGarageBySlug(tx.Context(t.Context()), "nobody")
	require.ErrorIs(t, err, domain.ErrPageNotFound)

	tx = dbtest.New(t).ExpectQueryRow("find_booking_garage_by_slug", dbtest.ErrRow(errBoom))
	_, err = repo().FindGarageBySlug(tx.Context(t.Context()), "qa-gara")
	require.ErrorIs(t, err, errBoom)

	tx = dbtest.New(t).ExpectQueryRow("find_booking_garage(", dbtest.Row(new(garageID)))
	id, err = repo().FindGarageOfBooking(tx.Context(t.Context()), goodUUID)
	require.NoError(t, err)
	assert.Equal(t, garageID, id)

	tx = dbtest.New(t).ExpectQueryRow("find_booking_garage(", dbtest.Row((*string)(nil)))
	_, err = repo().FindGarageOfBooking(tx.Context(t.Context()), goodUUID)
	require.ErrorIs(t, err, domain.ErrBookingNotFound)

	_, err = repo().FindGarageOfBooking(t.Context(), "not-a-uuid")
	require.ErrorIs(t, err, domain.ErrBookingNotFound, "no query for an id that cannot be one")

	tx = dbtest.New(t).ExpectQueryRow("find_booking_garage(", dbtest.ErrRow(errBoom))
	_, err = repo().FindGarageOfBooking(tx.Context(t.Context()), goodUUID)
	require.ErrorIs(t, err, errBoom)

	tx = dbtest.New(t).ExpectQuery("find_booking_owner_garages", dbtest.NewRows([]any{"g-1"}, []any{"g-2"}), nil)
	ids, err := repo().FindOwnerGarages(tx.Context(t.Context()), "owner1-qa")
	require.NoError(t, err)
	assert.Equal(t, []string{"g-1", "g-2"}, ids)

	tx = dbtest.New(t).ExpectQuery("find_booking_owner_garages", nil, errBoom)
	_, err = repo().FindOwnerGarages(tx.Context(t.Context()), "owner1-qa")
	require.ErrorIs(t, err, errBoom)

	tx = dbtest.New(t).ExpectQuery("find_booking_owner_garages", dbtest.NewRows([]any{"x"}).WithScanError(errBoom), nil)
	_, err = repo().FindOwnerGarages(tx.Context(t.Context()), "owner1-qa")
	require.ErrorIs(t, err, errBoom)

	tx = dbtest.New(t).ExpectQueryRow("delete_expired_unverified_bookings", dbtest.Row(3)).WithArgs(func(args []any) {
		require.Equal(t, []any{now}, args)
	})
	n, err := repo().DeleteExpiredUnverified(tx.Context(t.Context()), now)
	require.NoError(t, err)
	assert.Equal(t, 3, n)

	tx = dbtest.New(t).ExpectQueryRow("delete_expired_unverified_bookings", dbtest.ErrRow(errBoom))
	_, err = repo().DeleteExpiredUnverified(tx.Context(t.Context()), now)
	require.ErrorIs(t, err, errBoom)
}

func TestBookingIDsOfCustomer(t *testing.T) {
	t.Parallel()

	tx := dbtest.New(t).ExpectQuery("FROM bookings WHERE garage_id = $1 AND customer_id = $2", dbtest.NewRows([]any{"b-1"}, []any{"b-2"}), nil)
	ids, err := repo().BookingIDsOfCustomer(tx.Context(t.Context()), garageID, "c-1")
	require.NoError(t, err)
	assert.Equal(t, []string{"b-1", "b-2"}, ids)

	tx = dbtest.New(t).ExpectQuery("FROM bookings", nil, errBoom)
	_, err = repo().BookingIDsOfCustomer(tx.Context(t.Context()), garageID, "c-1")
	require.ErrorIs(t, err, errBoom)

	tx = dbtest.New(t).ExpectQuery("FROM bookings", dbtest.NewRows([]any{"x"}).WithScanError(errBoom), nil)
	_, err = repo().BookingIDsOfCustomer(tx.Context(t.Context()), garageID, "c-1")
	require.ErrorIs(t, err, errBoom)
}

func TestOwnerPage(t *testing.T) {
	t.Parallel()

	tx := dbtest.New(t).ExpectQueryRow("FROM booking_owner_pages", dbtest.Row("owner1-qa"))
	slug, err := repo().GetOwnerPage(tx.Context(t.Context()), "u-1")
	require.NoError(t, err)
	assert.Equal(t, "owner1-qa", slug)

	tx = dbtest.New(t).ExpectQueryRow("FROM booking_owner_pages", dbtest.ErrRow(pgx.ErrNoRows))
	slug, err = repo().GetOwnerPage(tx.Context(t.Context()), "u-1")
	require.NoError(t, err)
	assert.Empty(t, slug, "no page is no slug")

	tx = dbtest.New(t).ExpectQueryRow("FROM booking_owner_pages", dbtest.ErrRow(errBoom))
	_, err = repo().GetOwnerPage(tx.Context(t.Context()), "u-1")
	require.ErrorIs(t, err, errBoom)

	tx = dbtest.New(t).ExpectExec("INSERT INTO booking_owner_pages", dbtest.Tag(1), nil)
	require.NoError(t, repo().SaveOwnerPage(tx.Context(t.Context()), "u-1", "owner1-qa"))

	tx = dbtest.New(t).ExpectExec("DELETE FROM booking_owner_pages", dbtest.Tag(1), nil)
	require.NoError(t, repo().SaveOwnerPage(tx.Context(t.Context()), "u-1", ""))

	tx = dbtest.New(t).ExpectExec("DELETE FROM booking_owner_pages", dbtest.Tag(0), errBoom)
	require.ErrorIs(t, repo().SaveOwnerPage(tx.Context(t.Context()), "u-1", ""), errBoom)

	tx = dbtest.New(t).ExpectExec("INSERT INTO booking_owner_pages", dbtest.Tag(0), dbtest.UniqueViolation("idx_booking_owner_pages_slug_unique"))
	require.ErrorIs(t, repo().SaveOwnerPage(tx.Context(t.Context()), "u-1", "taken"), domain.ErrOwnerSlugTaken)

	tx = dbtest.New(t).ExpectExec("INSERT INTO booking_owner_pages", dbtest.Tag(0), errBoom)
	require.ErrorIs(t, repo().SaveOwnerPage(tx.Context(t.Context()), "u-1", "x-slug"), errBoom)
}

// bursts is what the two implementations share.
type bursts interface {
	Hit(ctx context.Context, key string, window time.Duration) (int, error)
	TryHit(ctx context.Context, key string, window time.Duration, limit int) (string, bool, error)
	Release(ctx context.Context, key, token string) error
	Set(ctx context.Context, key string, ttl time.Duration) error
	Has(ctx context.Context, key string) (bool, error)
}

func TestBurstsCountInARollingWindowAndKeepFlags(t *testing.T) {
	t.Parallel()

	clock := now

	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})

	t.Cleanup(func() { _ = client.Close() })

	for name, b := range map[string]bursts{
		"memory": repository.NewMemoryBursts(func() time.Time { return clock }),
		"redis":  repository.NewRedisBursts(client).WithClock(func() time.Time { return clock }),
	} {
		clock = now
		ctx := t.Context()

		// Three hits a minute apart.
		for i := 1; i <= 3; i++ {
			n, err := b.Hit(ctx, "garage:g-1", 10*time.Minute)
			require.NoError(t, err, name)
			assert.Equal(t, i, n, name)

			clock = clock.Add(time.Minute)
		}

		other, err := b.Hit(ctx, "garage:g-2", 10*time.Minute)
		require.NoError(t, err)
		assert.Equal(t, 1, other, "%s: each key counts on its own", name)

		// 8 minutes on, the first hit left the window of 10 minutes... not yet: 11 minutes after it.
		clock = now.Add(10*time.Minute + 30*time.Second)

		n, err := b.Hit(ctx, "garage:g-1", 10*time.Minute)
		require.NoError(t, err)
		assert.Equal(t, 3, n, "%s: the first hit rolled out of the window, the other two and this one are in", name)

		clock = now.Add(time.Hour)

		n, err = b.Hit(ctx, "garage:g-1", 10*time.Minute)
		require.NoError(t, err)
		assert.Equal(t, 1, n, "%s: every older hit is out", name)

		has, err := b.Has(ctx, "garage:g-1")
		require.NoError(t, err)
		assert.False(t, has, name)

		require.NoError(t, b.Set(ctx, "garage:g-1", time.Hour))

		has, err = b.Has(ctx, "garage:g-1")
		require.NoError(t, err)
		assert.True(t, has, name)

		has, err = b.Has(ctx, "garage:g-2")
		require.NoError(t, err)
		assert.False(t, has, "%s: a flag is its key's", name)
	}

	// The flags of both end with their time.
	memory := repository.NewMemoryBursts(func() time.Time { return clock })
	clock = now

	require.NoError(t, memory.Set(t.Context(), "k", time.Hour))

	clock = now.Add(61 * time.Minute)

	has, err := memory.Has(t.Context(), "k")
	require.NoError(t, err)
	assert.False(t, has, "the captcha goes off after an hour")

	server.FastForward(2 * time.Hour)

	has, err = repository.NewRedisBursts(client).Has(t.Context(), "garage:g-1")
	require.NoError(t, err)
	assert.False(t, has)
}

// TryHit takes a place only while the window has one, a refusal adds nothing, and
// Release gives a place back, so the places also return as the old hits roll out.
func TestBurstsTryHitTakesOnlyWhatIsFree(t *testing.T) {
	t.Parallel()

	clock := now

	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})

	t.Cleanup(func() { _ = client.Close() })

	for name, b := range map[string]bursts{
		"memory": repository.NewMemoryBursts(func() time.Time { return clock }),
		"redis":  repository.NewRedisBursts(client).WithClock(func() time.Time { return clock }),
	} {
		clock = now
		ctx := t.Context()
		hour := time.Hour

		take := func(key string) (string, bool) {
			token, ok, err := b.TryHit(ctx, key, hour, 3)
			require.NoError(t, err, name)

			return token, ok
		}

		var tokens []string

		for i := range 3 {
			token, ok := take("codes:a")
			assert.True(t, ok, "%s: place %d", name, i+1)
			assert.NotEmpty(t, token, name)

			tokens = append(tokens, token)
			clock = clock.Add(time.Minute)
		}

		// Refused, however often it is tried.
		for range 5 {
			token, ok := take("codes:a")
			assert.False(t, ok, name)
			assert.Empty(t, token, name)
		}

		_, ok := take("codes:b")
		assert.True(t, ok, "%s: each key on its own", name)

		// One place given back is one place, not more: the refusals added nothing and
		// took nothing away.
		require.NoError(t, b.Release(ctx, "codes:a", tokens[1]))

		_, ok = take("codes:a")
		assert.True(t, ok, name)

		_, ok = take("codes:a")
		assert.False(t, ok, name)

		// The first hit (at now) rolls out an hour on: one place is free again.
		clock = now.Add(hour + 30*time.Second)

		_, ok = take("codes:a")
		assert.True(t, ok, name)

		_, ok = take("codes:a")
		assert.False(t, ok, name)

		// A place already given back, or never taken, is not an error.
		require.NoError(t, b.Release(ctx, "codes:a", tokens[1]), name)
	}
}

func TestMemoryBurstsRefuseABadToken(t *testing.T) {
	t.Parallel()

	require.Error(t, repository.NewMemoryBursts(nil).Release(t.Context(), "k", "not-a-token"))
}

func TestRedisBurstsFail(t *testing.T) {
	t.Parallel()

	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	b := repository.NewRedisBursts(client)

	server.Close()

	_, err := b.Hit(t.Context(), "k", time.Minute)
	require.Error(t, err)

	_, _, err = b.TryHit(t.Context(), "k", time.Minute, 1)
	require.Error(t, err)
	require.Error(t, b.Release(t.Context(), "k", "token"))
	require.Error(t, b.Set(t.Context(), "k", time.Minute))

	_, err = b.Has(t.Context(), "k")
	require.Error(t, err)
}

func TestMemoryBurstsDefaultClock(t *testing.T) {
	t.Parallel()

	b := repository.NewMemoryBursts(nil)

	n, err := b.Hit(t.Context(), "k", time.Minute)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
}

func TestFindBookingByDocument(t *testing.T) {
	t.Parallel()

	tx := dbtest.New(t).ExpectQueryRow("converted_to_type = $2", dbtest.Row(bookingRow()...)).WithArgs(func(args []any) {
		assert.Equal(t, []any{garageID, "quote", goodUUID}, args)
	})
	b, err := repo().FindBookingByDocument(tx.Context(t.Context()), garageID, "quote", goodUUID)
	require.NoError(t, err)
	assert.Equal(t, bookingID, b.ID)

	tx = dbtest.New(t).ExpectQueryRow("converted_to_type", dbtest.ErrRow(pgx.ErrNoRows))
	_, err = repo().FindBookingByDocument(tx.Context(t.Context()), garageID, "quote", goodUUID)
	require.ErrorIs(t, err, domain.ErrBookingNotFound)

	tx = dbtest.New(t).ExpectQueryRow("converted_to_type", dbtest.ErrRow(errBoom))
	_, err = repo().FindBookingByDocument(tx.Context(t.Context()), garageID, "quote", goodUUID)
	require.ErrorIs(t, err, errBoom)
}

func TestReminderQueries(t *testing.T) {
	t.Parallel()

	tx := dbtest.New(t).ExpectQuery("booking_reminder_garages", dbtest.NewRows([]any{"g-1"}, []any{"g-2"}), nil).WithArgs(func(args []any) {
		assert.Equal(t, []any{now}, args)
	})
	ids, err := repo().ReminderGarages(tx.Context(t.Context()), now)
	require.NoError(t, err)
	assert.Equal(t, []string{"g-1", "g-2"}, ids)

	tx = dbtest.New(t).ExpectQuery("booking_reminder_garages", nil, errBoom)
	_, err = repo().ReminderGarages(tx.Context(t.Context()), now)
	require.ErrorIs(t, err, errBoom)

	tx = dbtest.New(t).ExpectQuery("booking_reminder_garages", dbtest.NewRows([]any{"x"}).WithScanError(errBoom), nil)
	_, err = repo().ReminderGarages(tx.Context(t.Context()), now)
	require.ErrorIs(t, err, errBoom)

	tx = dbtest.New(t).ExpectQuery("reminder_sent_at IS NULL", dbtest.NewRows(bookingRow(), bookingRow()), nil).WithArgs(func(args []any) {
		assert.Equal(t, []any{garageID, now}, args)
	})
	got, err := repo().ListReminderCandidates(tx.Context(t.Context()), garageID, now)
	require.NoError(t, err)
	assert.Len(t, got, 2)

	tx = dbtest.New(t).ExpectQuery("reminder_sent_at IS NULL", nil, errBoom)
	_, err = repo().ListReminderCandidates(tx.Context(t.Context()), garageID, now)
	require.ErrorIs(t, err, errBoom)

	tx = dbtest.New(t).ExpectQuery("reminder_sent_at IS NULL", dbtest.NewRows([]any{"x"}).WithScanError(errBoom), nil)
	_, err = repo().ListReminderCandidates(tx.Context(t.Context()), garageID, now)
	require.ErrorIs(t, err, errBoom)

	tx = dbtest.New(t).ExpectExec("SET reminder_sent_at", dbtest.Tag(1), nil).WithArgs(func(args []any) {
		assert.Equal(t, []any{garageID, bookingID, now}, args)
	})
	marked, err := repo().MarkReminded(tx.Context(t.Context()), garageID, bookingID, now)
	require.NoError(t, err)
	assert.True(t, marked)

	tx = dbtest.New(t).ExpectExec("SET reminder_sent_at", dbtest.Tag(0), nil)
	marked, err = repo().MarkReminded(tx.Context(t.Context()), garageID, bookingID, now)
	require.NoError(t, err)
	assert.False(t, marked, "only a confirmed booking with no reminder takes one")

	tx = dbtest.New(t).ExpectExec("SET reminder_sent_at", dbtest.Tag(0), errBoom)
	_, err = repo().MarkReminded(tx.Context(t.Context()), garageID, bookingID, now)
	require.ErrorIs(t, err, errBoom)
}
