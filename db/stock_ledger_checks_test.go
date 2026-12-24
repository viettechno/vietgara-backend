//go:build integration

package db_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/platform/db/pgtest"
)

// TestStockLedgerRefusesImpossibleMovements pins migrations 130 and 131: the database
// itself refuses a movement whose quantity is not positive or whose costs are
// negative, whatever writes it.
func TestStockLedgerRefusesImpossibleMovements(t *testing.T) {
	t.Parallel()

	pg := pgtest.StartMigrated(t)

	// A valid movement with one column made impossible (nil is NULL). CHECK runs
	// before the foreign keys, so the ids need not exist.
	for _, tc := range []struct {
		name, constraint  string
		quantity, average string
		entered, unitCost any
	}{
		{"zero quantity", "stock_transactions_quantity_check", "0", "0", nil, nil},
		{"negative quantity", "stock_transactions_quantity_check", "-1", "0", nil, nil},
		{"zero entered quantity", "stock_transactions_entered_quantity_check", "1", "0", "0", nil},
		{"negative unit cost", "stock_transactions_unit_cost_check", "1", "0", nil, "-1"},
		{"negative average cost", "stock_transactions_average_cost_after_check", "1", "-1", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := pg.Admin.ExecContext(t.Context(), `
				INSERT INTO stock_transactions (garage_id, part_id, type, quantity, unit_cost, entered_quantity, ref_type, average_cost_after)
				VALUES ($1, $2, 'in', $3, $4, $5, 'goods_receipt', $6)`,
				uuid.NewString(), uuid.NewString(), tc.quantity, tc.unitCost, tc.entered, tc.average)

			var pgErr *pq.Error
			require.ErrorAs(t, err, &pgErr)
			assert.Equal(t, "23514", string(pgErr.Code), "check_violation")
			assert.Equal(t, tc.constraint, pgErr.Constraint)
		})
	}

	var invalid int
	require.NoError(t, pg.Admin.QueryRowContext(t.Context(), `
		SELECT count(*) FROM pg_constraint
		WHERE conrelid = 'public.stock_transactions'::regclass AND contype = 'c' AND NOT convalidated`).Scan(&invalid))
	assert.Zero(t, invalid, "every check is validated")
}
