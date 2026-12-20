package repository_test

import (
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/internal/platform/db/dbtest"
	"github.com/viettechno/vietgara-backend/pkg/baytype"
)

func bayRow() []any {
	return []any{bayID, garageID, "Lift 1", "lift", true, 2, now, now}
}

func TestBays(t *testing.T) {
	t.Parallel()

	t.Run("list", func(t *testing.T) {
		t.Parallel()

		tx := dbtest.New(t).ExpectQuery("FROM bays WHERE garage_id = $1 AND ($2 OR is_active)", dbtest.NewRows(bayRow(), bayRow()), nil).
			WithArgs(func(args []any) { require.Equal(t, []any{garageID, true}, args) })
		got, err := repo().ListBays(tx.Context(t.Context()), garageID, true)
		require.NoError(t, err)
		require.Len(t, got, 2)
		assert.Equal(t, domain.Bay{
			ID: bayID, GarageID: garageID, Name: "Lift 1", Type: baytype.Lift, IsActive: true, SortOrder: 2, CreatedAt: now, UpdatedAt: now,
		}, got[0])

		tx = dbtest.New(t).ExpectQuery("FROM bays", nil, errBoom)
		_, err = repo().ListBays(tx.Context(t.Context()), garageID, false)
		require.ErrorIs(t, err, errBoom)

		tx = dbtest.New(t).ExpectQuery("FROM bays", dbtest.NewRows([]any{"x"}).WithScanError(errBoom), nil)
		_, err = repo().ListBays(tx.Context(t.Context()), garageID, false)
		require.ErrorIs(t, err, errBoom)
	})

	t.Run("active ones, shared when a booking is placed", func(t *testing.T) {
		t.Parallel()

		tx := dbtest.New(t).ExpectQuery("AND is_active ORDER BY sort_order, lower(name), id FOR SHARE", dbtest.NewRows(bayRow()), nil)
		got, err := repo().ActiveBays(tx.Context(t.Context()), garageID, true)
		require.NoError(t, err)
		require.Len(t, got, 1)

		tx = dbtest.New(t).ExpectQuery("AND is_active ORDER BY sort_order, lower(name), id", dbtest.NewRows(), nil)
		got, err = repo().ActiveBays(tx.Context(t.Context()), garageID, false)
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("find", func(t *testing.T) {
		t.Parallel()

		tx := dbtest.New(t).ExpectQueryRow("FROM bays WHERE garage_id = $1 AND id = $2", dbtest.Row(bayRow()...))
		b, err := repo().FindBay(tx.Context(t.Context()), garageID, bayID, false)
		require.NoError(t, err)
		assert.Equal(t, baytype.Lift, b.Type)

		tx = dbtest.New(t).ExpectQueryRow("FOR UPDATE", dbtest.Row(bayRow()...))
		_, err = repo().FindBay(tx.Context(t.Context()), garageID, bayID, true)
		require.NoError(t, err)

		tx = dbtest.New(t).ExpectQueryRow("FROM bays", dbtest.ErrRow(pgx.ErrNoRows))
		_, err = repo().FindBay(tx.Context(t.Context()), garageID, bayID, false)
		require.ErrorIs(t, err, domain.ErrBayNotFound)

		tx = dbtest.New(t).ExpectQueryRow("FROM bays", dbtest.ErrRow(errBoom))
		_, err = repo().FindBay(tx.Context(t.Context()), garageID, bayID, false)
		require.ErrorIs(t, err, errBoom)
	})

	t.Run("create", func(t *testing.T) {
		t.Parallel()

		b := &domain.Bay{ID: bayID, GarageID: garageID, Name: "Lift 1", Type: baytype.Lift, IsActive: true}

		tx := dbtest.New(t).ExpectQueryRow("INSERT INTO bays", dbtest.Row(now, now)).WithArgs(func(args []any) {
			require.Equal(t, []any{bayID, garageID, "Lift 1", "lift", true, 0}, args)
		})
		require.NoError(t, repo().CreateBay(tx.Context(t.Context()), b))
		assert.Equal(t, now, b.CreatedAt)

		tx = dbtest.New(t).ExpectQueryRow("INSERT INTO bays", dbtest.ErrRow(dbtest.UniqueViolation("idx_bays_garage_name_unique")))
		require.ErrorIs(t, repo().CreateBay(tx.Context(t.Context()), b), domain.ErrBayNameTaken)

		tx = dbtest.New(t).ExpectQueryRow("INSERT INTO bays", dbtest.ErrRow(dbtest.UniqueViolation("another_index")))
		err := repo().CreateBay(tx.Context(t.Context()), b)
		require.Error(t, err)
		require.NotErrorIs(t, err, domain.ErrBayNameTaken)
	})

	t.Run("save writes every mutable column", func(t *testing.T) {
		t.Parallel()

		b := &domain.Bay{ID: bayID, GarageID: garageID, Name: "Lift 1", Type: baytype.Wash, IsActive: false, SortOrder: 4}

		tx := dbtest.New(t).ExpectQueryRow("UPDATE bays SET", dbtest.Row(now)).WithArgs(func(args []any) {
			require.Equal(t, []any{garageID, bayID, "Lift 1", "wash", false, 4}, args, "the keys, name, type, is_active and sort_order")
		})
		require.NoError(t, repo().SaveBay(tx.Context(t.Context()), b))
		assert.Equal(t, now, b.UpdatedAt)

		tx = dbtest.New(t).ExpectQueryRow("UPDATE bays SET", dbtest.ErrRow(pgx.ErrNoRows))
		require.ErrorIs(t, repo().SaveBay(tx.Context(t.Context()), b), domain.ErrBayNotFound)

		tx = dbtest.New(t).ExpectQueryRow("UPDATE bays SET", dbtest.ErrRow(dbtest.UniqueViolation("idx_bays_garage_name_unique")))
		require.ErrorIs(t, repo().SaveBay(tx.Context(t.Context()), b), domain.ErrBayNameTaken)

		tx = dbtest.New(t).ExpectQueryRow("UPDATE bays SET", dbtest.ErrRow(errBoom))
		require.ErrorIs(t, repo().SaveBay(tx.Context(t.Context()), b), errBoom)
	})

	t.Run("the future bookings of a bay", func(t *testing.T) {
		t.Parallel()

		tx := dbtest.New(t).ExpectQuery("FROM bookings", dbtest.NewRows([]any{"b-1"}, []any{"b-2"}), nil).WithArgs(func(args []any) {
			require.Equal(t, []any{garageID, bayID, now, 20}, args)
		})
		ids, err := repo().FutureBookingIDsOfBay(tx.Context(t.Context()), garageID, bayID, now, 20)
		require.NoError(t, err)
		assert.Equal(t, []string{"b-1", "b-2"}, ids)

		tx = dbtest.New(t).ExpectQuery("FROM bookings", nil, errBoom)
		_, err = repo().FutureBookingIDsOfBay(tx.Context(t.Context()), garageID, bayID, now, 20)
		require.ErrorIs(t, err, errBoom)

		tx = dbtest.New(t).ExpectQuery("FROM bookings", dbtest.NewRows([]any{1}).WithScanError(errBoom), nil)
		_, err = repo().FutureBookingIDsOfBay(tx.Context(t.Context()), garageID, bayID, now, 20)
		require.ErrorIs(t, err, errBoom)
	})
}
