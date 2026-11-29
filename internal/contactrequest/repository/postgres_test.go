package repository_test

import (
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/contactrequest/domain"
	"github.com/viettechno/vietgara-backend/internal/contactrequest/repository"
	"github.com/viettechno/vietgara-backend/internal/platform/db/dbtest"
)

var errBoom = errors.New("boom")

const requestID = "11111111-1111-1111-1111-111111111111"

func row() []any {
	at := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)

	return []any{requestID, "An", "", "0938038621", "", "", "vi", "handled", "Đã gọi", "Trần Hỗ Trợ", &at, at}
}

func TestStaffQueries(t *testing.T) {
	t.Parallel()

	repo := repository.NewPostgresRepository(nil)
	note := "x"
	tx := dbtest.New(t).
		ExpectQueryRow("count(*)", dbtest.Row(3, 1)).
		ExpectQuery("FROM contact_requests c", dbtest.NewRows(row()), nil).
		ExpectQueryRow("count(*)", dbtest.ErrRow(errBoom)).
		ExpectQueryRow("count(*)", dbtest.Row(3, 1)).
		ExpectQuery("FROM contact_requests c", nil, errBoom).
		ExpectQueryRow("count(*)", dbtest.Row(3, 1)).
		ExpectQuery("FROM contact_requests c", dbtest.NewRows(row()).WithErr(errBoom), nil).
		ExpectQueryRow("count(*)", dbtest.Row(3, 1)).
		ExpectQuery("FROM contact_requests c", dbtest.NewRows([]any{requestID}), nil).
		ExpectQueryRow("WHERE c.id", dbtest.Row(row()...)).
		ExpectQueryRow("WHERE c.id", dbtest.ErrRow(pgx.ErrNoRows)).
		ExpectQueryRow("RETURNING old.status", dbtest.Row("new", "old note")).
		WithArgs(func(args []any) {
			assert.Equal(t, []any{requestID, "handled", true, "x"}, args[:4], "the canonical form of the id reaches the database")
		}).
		ExpectQueryRow("RETURNING old.status", dbtest.ErrRow(pgx.ErrNoRows)).
		ExpectQueryRow("RETURNING old.status", dbtest.ErrRow(errBoom)).
		ExpectQueryRow("count(*)", dbtest.Row(3, 1)).
		ExpectQuery("WHERE c.status = $3", dbtest.NewRows(), nil).
		ExpectQueryRow("count(*)", dbtest.Row(3, 1)).
		ExpectQuery("ORDER BY", dbtest.NewRows(), nil).
		WithArgs(func(args []any) { assert.Equal(t, []any{20, 0}, args, "no status filter") }).
		ExpectQueryRow("purge_contact_requests", dbtest.Row(2)).
		ExpectQueryRow("purge_contact_requests", dbtest.ErrRow(errBoom))
	ctx := tx.Context(t.Context())

	list, total, newCount, err := repo.List(ctx, domain.StatusHandled, 20, 0)
	require.NoError(t, err)
	assert.Equal(t, 3, total)
	assert.Equal(t, 1, newCount)
	require.Len(t, list, 1)
	assert.Equal(t, "Trần Hỗ Trợ", list[0].UpdatedByName)

	for range 4 {
		_, _, _, err = repo.List(ctx, "", 20, 0)
		require.Error(t, err)
	}

	got, err := repo.Get(ctx, requestID)
	require.NoError(t, err)
	assert.Equal(t, domain.StatusHandled, got.Status)

	_, err = repo.Get(ctx, requestID)
	require.ErrorIs(t, err, domain.ErrNotFound)

	upd := domain.Update{Status: domain.StatusHandled, Note: &note}
	status, before, err := repo.Update(ctx, "{"+requestID+"}", upd, "", time.Now())
	require.NoError(t, err)
	assert.Equal(t, domain.StatusNew, status)
	assert.Equal(t, "old note", before)

	_, _, err = repo.Update(ctx, requestID, upd, "", time.Now())
	require.ErrorIs(t, err, domain.ErrNotFound)
	_, _, err = repo.Update(ctx, requestID, upd, "", time.Now())
	require.ErrorIs(t, err, errBoom)

	_, _, _, err = repo.List(ctx, domain.StatusNew, 20, 0)
	require.NoError(t, err)
	_, _, _, err = repo.List(ctx, "", 20, 0)
	require.NoError(t, err)

	n, err := repo.Purge(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, n)

	_, err = repo.Purge(ctx)
	require.ErrorIs(t, err, errBoom)
}
