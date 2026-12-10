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

// TestCustomerEmailMigrationRefusesDuplicates is E2E-BKG-009 (Release 14.0,
// FR-CUS-01): the migration that makes a customer's e-mail unique per garage
// stops while duplicates exist, names them, and creates the index once they are
// gone.
func TestCustomerEmailMigrationRefusesDuplicates(t *testing.T) {
	t.Parallel()

	pg := pgtest.StartMigrated(t)
	ctx := t.Context()
	owner, garage, other := uuid.NewString(), uuid.NewString(), uuid.NewString()

	exec := func(query string, args ...any) {
		t.Helper()

		_, err := pg.Admin.ExecContext(ctx, query, args...)
		require.NoError(t, err)
	}

	indexExists := func() bool {
		var exists bool

		require.NoError(t, pg.Admin.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM pg_indexes WHERE indexname = 'idx_customers_garage_email_unique')`).Scan(&exists))

		return exists
	}

	// The release before the rule: no index, so two customers can share an e-mail
	// (every later migration down, then 113 down).
	const emailMigration = 113

	for range MIGRATION_CURRENT_VERSION - emailMigration + 1 {
		require.NoError(t, db.RollbackLastMigration(pg.SuperDSN(), MIGRATIONS_PATH))
	}

	version, _, err := db.GetMigrationVersion(pg.SuperDSN(), MIGRATIONS_PATH)
	require.NoError(t, err)
	require.Equal(t, uint(emailMigration-1), version)
	require.False(t, indexExists())

	exec(`INSERT INTO users (id, email, full_name) VALUES ($1, 'owner@x.test', 'Owner')`, owner)
	exec(`INSERT INTO garages (id, user_id, name) VALUES ($1, $2, 'A'), ($3, $2, 'B')`, garage, owner, other)

	dupA, dupB := uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO customers (id, garage_id, full_name, email) VALUES ($1, $2, 'One', 'Dup@test'), ($3, $2, 'Two', 'dup@test')`, dupA, garage, dupB)
	exec(`INSERT INTO customers (garage_id, full_name, email) VALUES ($1, 'Elsewhere', 'dup@test'), ($2, 'No mail', NULL), ($2, 'No mail 2', NULL)`, other, garage)

	// The pre-check query of Database Design 11.2 lists the garage and the e-mail.
	shared := queryRows(t, pg, `SELECT garage_id::text, lower(email), count(*)::text FROM customers
		WHERE deleted_at IS NULL AND email IS NOT NULL GROUP BY garage_id, lower(email) HAVING count(*) > 1`)
	require.Equal(t, [][]string{{garage, "dup@test", "2"}}, shared, "one e-mail, in one garage, is shared")

	// The migration stops, names the duplicates and creates nothing.
	err = db.RunMigrations(pg.SuperDSN(), MIGRATIONS_PATH)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "customers share an e-mail within a garage")
	assert.Contains(t, err.Error(), garage)
	assert.Contains(t, err.Error(), "dup@test")
	assert.False(t, indexExists())

	// A failed migration leaves the database dirty at its version: fix the data,
	// mark the last good version and run it again.
	exec(`UPDATE customers SET deleted_at = now() WHERE id = $1`, dupB)
	require.NoError(t, db.ForceMigrationVersion(pg.SuperDSN(), MIGRATIONS_PATH, emailMigration-1))
	require.NoError(t, db.RunMigrations(pg.SuperDSN(), MIGRATIONS_PATH))
	assert.True(t, indexExists())

	// And the rule holds: the same e-mail without regard to case is refused, a
	// deleted customer's is free again, and another garage may use it.
	_, err = pg.Admin.ExecContext(ctx, `INSERT INTO customers (garage_id, full_name, email) VALUES ($1, 'Three', 'DUP@TEST')`, garage)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "idx_customers_garage_email_unique")

	exec(`UPDATE customers SET deleted_at = now() WHERE id = $1`, dupA)
	exec(`INSERT INTO customers (garage_id, full_name, email) VALUES ($1, 'Three', 'DUP@TEST')`, garage)
}

// TestBookingPermissionsReachTheExistingDefaultRoles pins what migration 108
// does (LLD 12.7, D24): the default roles that exist when Release 14.0 is
// installed get the booking permissions of their template, a custom role gets
// none, and rolling the migration back takes them away again.
func TestBookingPermissionsReachTheExistingDefaultRoles(t *testing.T) {
	t.Parallel()

	pg := pgtest.StartMigrated(t)
	ctx := t.Context()
	owner := uuid.NewString()

	// Back to the release before the permissions: 108 down, then the enum values
	// stay (Postgres cannot drop them).
	for range MIGRATION_CURRENT_VERSION - 107 {
		require.NoError(t, db.RollbackLastMigration(pg.SuperDSN(), MIGRATIONS_PATH))
	}

	_, err := pg.Admin.ExecContext(ctx, `INSERT INTO users (id, email, full_name) VALUES ($1, 'owner@x.test', 'Owner')`, owner)
	require.NoError(t, err)

	roles := map[string]string{}

	for _, key := range []string{"manager", "accountant", "service_advisor", "technician", "inventory_staff", ""} {
		id := uuid.NewString()
		roles[key] = id

		var defaultKey any
		if key != "" {
			defaultKey = key
		}

		_, err := pg.Admin.ExecContext(ctx, `INSERT INTO roles (id, owner_user_id, name, default_key) VALUES ($1, $2, $3, $4::default_role)`,
			id, owner, "role "+key, defaultKey)
		require.NoError(t, err)

		_, err = pg.Admin.ExecContext(ctx, `INSERT INTO role_permissions (role_id, permission) VALUES ($1, 'customer.read')`, id)
		require.NoError(t, err)
	}

	permissions := func(role string) []string {
		var got []string

		for _, row := range queryRows(t, pg, `SELECT permission::text FROM role_permissions
			WHERE role_id = '`+role+`' AND permission::text LIKE 'booking.%' ORDER BY 1`) {
			got = append(got, row[0])
		}

		return got
	}

	require.NoError(t, db.RunMigrations(pg.SuperDSN(), MIGRATIONS_PATH))

	both, read := []string{"booking.read", "booking.write"}, []string{"booking.read"}
	assert.Equal(t, both, permissions(roles["manager"]))
	assert.Equal(t, both, permissions(roles["service_advisor"]))
	assert.Equal(t, read, permissions(roles["accountant"]))
	assert.Empty(t, permissions(roles["technician"]))
	assert.Empty(t, permissions(roles["inventory_staff"]))
	assert.Empty(t, permissions(roles[""]), "a custom role is not changed")

	// Rolling the release back takes the grants away again.
	for range MIGRATION_CURRENT_VERSION - 107 {
		require.NoError(t, db.RollbackLastMigration(pg.SuperDSN(), MIGRATIONS_PATH))
	}

	assert.Empty(t, permissions(roles["manager"]), "rolled back")
}

// queryRows runs a query as the superuser and returns its rows as text.
func queryRows(t *testing.T, pg *pgtest.Postgres, query string) [][]string {
	t.Helper()

	rows, err := pg.Admin.QueryContext(t.Context(), query)
	require.NoError(t, err)

	defer func() { _ = rows.Close() }()

	columns, err := rows.Columns()
	require.NoError(t, err)

	var out [][]string

	for rows.Next() {
		cells := make([]string, len(columns))
		dest := make([]any, len(columns))

		for i := range cells {
			dest[i] = &cells[i]
		}

		require.NoError(t, rows.Scan(dest...))

		out = append(out, cells)
	}

	require.NoError(t, rows.Err())

	return out
}
