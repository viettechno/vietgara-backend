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

// TestUnusedTrialsAreDeleted pins migration 114 (FR-LIC-01, E2E-LIC-001): the
// trials that e-mail verification started for owners without a garage go, with
// their payment requests and credit ledger rows; a trial of an owner with a
// garage (even an inactive one), a paid subscription and a trial holding credit
// stay. Running the migration again deletes nothing more.
func TestUnusedTrialsAreDeleted(t *testing.T) {
	t.Parallel()

	pg := pgtest.StartMigrated(t)
	ctx := t.Context()

	const (
		trialPlan   = "00000000-0000-4000-8000-000000000001"
		starterPlan = "00000000-0000-4000-8000-000000000002"
	)

	exec := func(query string, args ...any) {
		t.Helper()

		_, err := pg.Admin.ExecContext(ctx, query, args...)
		require.NoError(t, err)
	}

	// The release before the migration.
	require.NoError(t, db.RollbackLastMigration(pg.SuperDSN(), MIGRATIONS_PATH))

	version, _, err := db.GetMigrationVersion(pg.SuperDSN(), MIGRATIONS_PATH)
	require.NoError(t, err)
	require.Equal(t, uint(MIGRATION_CURRENT_VERSION-1), version)

	newUser := func(name string) string {
		id := uuid.NewString()
		exec(`INSERT INTO users (id, email, full_name) VALUES ($1, $2, $3)`, id, name+"@x.test", name)

		return id
	}

	subscribe := func(user, plan, status string, credit int64) string {
		id := uuid.NewString()
		exec(`INSERT INTO subscriptions (id, user_id, plan_id, status, current_period_start, current_period_end, credit_balance)
			VALUES ($1, $2, $3, $4::subscription_status, now(), now() + interval '60 days', $5)`, id, user, plan, status, credit)

		return id
	}

	idle := newUser("idle")
	idleSub := subscribe(idle, trialPlan, "trial", 0)

	// The idle owner had asked for a plan: a request and its ledger row hang off the trial.
	request := uuid.NewString()
	exec(`INSERT INTO plan_payment_requests (id, user_id, subscription_id, kind, plan_id, reference, quoted_amount,
			credit_applied, amount_due, credit_surplus, period_days, unused_days)
		VALUES ($1, $2, $3, 'change', $4, 'VG-IDLE01', 100, 0, 100, 0, 60, 60)`, request, idle, idleSub, starterPlan)
	exec(`INSERT INTO credit_ledger (user_id, kind, amount, balance_after, plan_payment_request_id)
		VALUES ($1, 'adjustment', 0, 0, $2)`, idle, request)

	withGarage := newUser("with-garage")
	subscribe(withGarage, trialPlan, "trial", 0)
	exec(`INSERT INTO garages (user_id, name, status) VALUES ($1, 'Closed', 'inactive')`, withGarage)

	paid := newUser("paid")
	subscribe(paid, starterPlan, "active", 0)

	holder := newUser("holder")
	subscribe(holder, trialPlan, "trial", 500000)

	require.NoError(t, db.RunMigrations(pg.SuperDSN(), MIGRATIONS_PATH))

	remaining := func() []string {
		var emails []string

		for _, row := range queryRows(t, pg, `SELECT u.full_name FROM subscriptions s JOIN users u ON u.id = s.user_id ORDER BY 1`) {
			emails = append(emails, row[0])
		}

		return emails
	}

	assert.Equal(t, []string{"holder", "paid", "with-garage"}, remaining())
	assert.Empty(t, queryRows(t, pg, `SELECT 1 FROM plan_payment_requests`), "the request went with the trial")
	assert.Empty(t, queryRows(t, pg, `SELECT 1 FROM credit_ledger`), "and so did its ledger row")

	// Idempotent: the statements delete nothing the second time.
	require.NoError(t, db.RollbackLastMigration(pg.SuperDSN(), MIGRATIONS_PATH))
	require.NoError(t, db.RunMigrations(pg.SuperDSN(), MIGRATIONS_PATH))
	assert.Equal(t, []string{"holder", "paid", "with-garage"}, remaining())
}
