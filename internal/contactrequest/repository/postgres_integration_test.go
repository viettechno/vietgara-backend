//go:build integration

package repository_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/contactrequest/domain"
	"github.com/viettechno/vietgara-backend/internal/contactrequest/repository"
	platformdb "github.com/viettechno/vietgara-backend/internal/platform/db"
	"github.com/viettechno/vietgara-backend/internal/platform/db/pgtest"
)

func request(hash string) *domain.Request {
	return &domain.Request{
		ID: uuid.NewString(), Name: "Nguyễn Văn A", Phone: "0938038621", Locale: "vi",
		ConsentAt: time.Now().UTC(), SourceIPHash: hash, Status: domain.StatusNew,
	}
}

// TestContactRequestsUnderTheApplicationRole stores and counts requests as the
// application role, and checks what that role may not do: change a request
// other than its status, or delete one.
func TestContactRequestsUnderTheApplicationRole(t *testing.T) {
	pg := pgtest.StartMigrated(t)
	ctx := t.Context()
	pool := pg.AppPool(t)
	repo := repository.NewPostgresRepository(pool)

	first := request("hash-a")
	first.GarageName, first.Email, first.Message, first.UserAgent = "Gara Minh Phát", "a@example.com", "Demo", "Mozilla/5.0"
	require.NoError(t, repo.Create(ctx, first))
	assert.WithinDuration(t, time.Now(), first.CreatedAt, time.Minute, "the creation time is read back")

	require.NoError(t, repo.Create(ctx, request("hash-a")), "optional fields may be empty")
	require.NoError(t, repo.Create(ctx, request("hash-b")))

	n, err := repo.CountSince(ctx, "hash-a", time.Now().Add(-time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 2, n, "only the requests of that source")

	n, err = repo.CountSince(ctx, "hash-a", time.Now().Add(time.Hour))
	require.NoError(t, err)
	assert.Zero(t, n, "requests older than the window are not counted")

	q := platformdb.QuerierFromContext(ctx, pool)

	_, err = q.Exec(ctx, `UPDATE contact_requests SET status = 'handled' WHERE id = $1`, first.ID)
	require.NoError(t, err, "support may mark a request handled")

	_, err = q.Exec(ctx, `UPDATE contact_requests SET status = 'archived' WHERE id = $1`, first.ID)
	require.ErrorContains(t, err, "contact_requests_status_check", "the status is one of the two values")

	_, err = q.Exec(ctx, `UPDATE contact_requests SET name = 'Someone else' WHERE id = $1`, first.ID)
	require.ErrorContains(t, err, "permission denied", "the application role may not rewrite a request")

	_, err = q.Exec(ctx, `DELETE FROM contact_requests WHERE id = $1`, first.ID)
	require.ErrorContains(t, err, "permission denied", "the application role may not delete a request")

	bad := request("hash-c")
	bad.Locale = "fr"
	require.ErrorContains(t, repo.Create(ctx, bad), "contact_requests_locale_check")
}

// TestContactRequestsForStaff lists, updates and purges requests as the
// application role (G-34, CS-05): a status change keeps the note, the
// staff member's name is read back, and only the function deletes requests,
// those sent before the cutoff.
func TestContactRequestsForStaff(t *testing.T) {
	pg := pgtest.StartMigrated(t)
	ctx := t.Context()
	pool := pg.AppPool(t)
	repo := repository.NewPostgresRepository(pool)

	staff := uuid.NewString()
	_, err := pg.Admin.ExecContext(ctx, `INSERT INTO users (id, email, full_name) VALUES ($1, 'staff@example.com', 'Trần Hỗ Trợ')`, staff)
	require.NoError(t, err)

	old, recent, other := request("h1"), request("h2"), request("h3")
	for _, r := range []*domain.Request{old, recent, other} {
		require.NoError(t, repo.Create(ctx, r))
	}

	_, err = pg.Admin.ExecContext(ctx, `UPDATE contact_requests SET created_at = now() - interval '13 months' WHERE id = $1`, old.ID)
	require.NoError(t, err)

	list, total, newCount, err := repo.List(ctx, "", 10, 0)
	require.NoError(t, err)
	assert.Equal(t, 3, total)
	assert.Equal(t, 3, newCount)
	require.Len(t, list, 3)
	assert.Equal(t, old.ID, list[2].ID, "newest first")

	note := "Đã gọi lại, hẹn demo 3/12"
	now := time.Now().UTC().Truncate(time.Second)
	status, before, err := repo.Update(ctx, recent.ID, domain.Update{Status: domain.StatusHandled, Note: &note}, staff, now)
	require.NoError(t, err)
	assert.Equal(t, domain.StatusNew, status)
	assert.Empty(t, before)

	got, err := repo.Get(ctx, recent.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.StatusHandled, got.Status)
	assert.Equal(t, note, got.Note)
	assert.Equal(t, "Trần Hỗ Trợ", got.UpdatedByName)
	require.NotNil(t, got.UpdatedAt)
	assert.WithinDuration(t, now, *got.UpdatedAt, time.Second)

	status, before, err = repo.Update(ctx, recent.ID, domain.Update{Status: domain.StatusNew}, staff, now)
	require.NoError(t, err)
	assert.Equal(t, domain.StatusHandled, status, "the status it had")
	assert.Equal(t, note, before, "the note it had")

	got, err = repo.Get(ctx, recent.ID)
	require.NoError(t, err)
	assert.Equal(t, note, got.Note, "a status change keeps the note")

	empty := ""
	_, _, err = repo.Update(ctx, recent.ID, domain.Update{Status: domain.StatusHandled, Note: &empty}, staff, now)
	require.NoError(t, err)
	got, err = repo.Get(ctx, recent.ID)
	require.NoError(t, err)
	assert.Empty(t, got.Note, "an empty note clears it")

	handled, total, newCount, err := repo.List(ctx, domain.StatusHandled, 10, 0)
	require.NoError(t, err)
	assert.Equal(t, 1, total)
	assert.Equal(t, 2, newCount, "the new count ignores the filter")
	require.Len(t, handled, 1)

	_, err = repo.Get(ctx, uuid.NewString())
	require.ErrorIs(t, err, domain.ErrNotFound)
	_, err = repo.Get(ctx, "not-a-uuid")
	require.ErrorIs(t, err, domain.ErrNotFound)
	_, _, err = repo.Update(ctx, uuid.NewString(), domain.Update{Status: domain.StatusNew}, staff, now)
	require.ErrorIs(t, err, domain.ErrNotFound)
	_, _, err = repo.Update(ctx, "x", domain.Update{Status: domain.StatusNew}, staff, now)
	require.ErrorIs(t, err, domain.ErrNotFound)
	_, err = repo.Get(ctx, "{"+recent.ID+"}")
	require.NoError(t, err, "the brace form of an id is read, not refused by the driver")

	deleted, err := repo.Purge(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, deleted, "only the request older than 12 months")

	_, err = repo.Get(ctx, old.ID)
	require.ErrorIs(t, err, domain.ErrNotFound)

	_, total, _, err = repo.List(ctx, "", 10, 0)
	require.NoError(t, err)
	assert.Equal(t, 2, total)
}
