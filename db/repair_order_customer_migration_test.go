//go:build integration

package db_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/db"
	"github.com/viettechno/vietgara-backend/internal/platform/db/pgtest"
)

// TestRepairOrdersGetTheirCustomer pins migration 129: an order from a quote
// takes the quote's customer; any other takes whoever owned the vehicle when
// it was created, read back from the owner changes in the audit log. The
// backfill does not count as an update of the order, moves a receivable to the
// order's customer, and an insert that names no customer gets one.
func TestRepairOrdersGetTheirCustomer(t *testing.T) {
	t.Parallel()

	pg := pgtest.StartMigrated(t)
	ctx := t.Context()

	const customerMigration = 129

	for range MIGRATION_CURRENT_VERSION - customerMigration + 1 {
		require.NoError(t, db.RollbackLastMigration(pg.SuperDSN(), MIGRATIONS_PATH))
	}

	exec := func(query string, args ...any) {
		t.Helper()

		_, err := pg.Admin.ExecContext(ctx, query, args...)
		require.NoError(t, err)
	}

	user, garage := uuid.NewString(), uuid.NewString()
	first, second, third := uuid.NewString(), uuid.NewString(), uuid.NewString()
	sold, kept := uuid.NewString(), uuid.NewString()

	exec(`INSERT INTO users (id, email, full_name) VALUES ($1, 'o@x.test', 'Owner')`, user)
	exec(`INSERT INTO garages (id, user_id, name) VALUES ($1, $2, 'A')`, garage, user)
	exec(`INSERT INTO customers (id, garage_id, full_name) VALUES ($1, $4, 'first'), ($2, $4, 'second'), ($3, $4, 'third')`,
		first, second, third, garage)
	// One vehicle sold twice (first, then second, then third), one never sold.
	exec(`INSERT INTO vehicles (id, garage_id, customer_id, license_plate) VALUES ($1, $3, $4, '51F-1'), ($2, $3, $5, '51F-2')`,
		sold, kept, garage, third, second)

	for _, change := range []struct{ from, at string }{{first, "2026-02-01"}, {second, "2026-04-01"}} {
		exec(`INSERT INTO audit_log (garage_id, action, entity_type, entity_id, before, created_at)
			VALUES ($1, 'vehicle.owner_changed', 'vehicle', $2, jsonb_build_object('customer_id', $3::text), $4)`,
			garage, sold, change.from, change.at)
	}

	quote := uuid.NewString()
	exec(`INSERT INTO quotes (id, garage_id, customer_id, vehicle_id, customer_name, vehicle_license_plate, number)
		VALUES ($1, $2, $3, $4, 'first', '51F-1', 'BG-1')`, quote, garage, first, sold)

	order := func(number, vehicle, createdAt string, quoteID any) {
		exec(`INSERT INTO repair_orders (id, garage_id, quote_id, vehicle_id, customer_name, vehicle_license_plate, number, created_at, updated_at)
			VALUES ($1, $2, $3, $4, 'x', '51F', $5, $6, $6)`, uuid.NewString(), garage, quoteID, vehicle, number, createdAt)
	}

	order("from-quote", sold, "2026-05-01", quote) // converted after both sales: still the quote's customer
	order("before-sales", sold, "2026-01-01", nil)
	order("between-sales", sold, "2026-03-01", nil)
	order("after-sales", sold, "2026-05-01", nil)
	order("never-sold", kept, "2026-01-01", nil)

	// A receivable made after the sales for the order made before them.
	settlement := uuid.NewString()
	exec(`INSERT INTO settlements (id, garage_id, repair_order_id, vehicle_license_plate, customer_name, number, total_amount)
		SELECT $1, garage_id, id, '51F', 'x', 'QT-1', 1000 FROM repair_orders WHERE number = 'before-sales'`, settlement)
	exec(`INSERT INTO receivables (garage_id, settlement_id, settlement_number, customer_id, customer_name, vehicle_license_plate,
		total_amount, due_date) VALUES ($1, $2, 'QT-1', $3, 'x', '51F', 1000, '2026-06-01')`, garage, settlement, third)

	require.NoError(t, db.RunMigrations(pg.SuperDSN(), MIGRATIONS_PATH))

	// What the previous release inserts after the migration.
	order("old-release", sold, "2026-06-01", nil)

	got := map[string]string{}
	for _, row := range queryRows(t, pg, `SELECT ro.number, c.full_name FROM repair_orders ro JOIN customers c ON c.id = ro.customer_id`) {
		got[row[0]] = row[1]
	}

	assert.Equal(t, map[string]string{
		"from-quote": "first", "before-sales": "first", "between-sales": "second",
		"after-sales": "third", "never-sold": "second", "old-release": "third",
	}, got)
	assert.Equal(t, [][]string{{"first"}},
		queryRows(t, pg, `SELECT c.full_name FROM receivables r JOIN customers c ON c.id = r.customer_id`))
	assert.Empty(t, queryRows(t, pg, `SELECT 1 FROM repair_orders WHERE updated_at <> created_at`))
}
