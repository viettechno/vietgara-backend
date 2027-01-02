//go:build integration

package db_test

import (
	"context"
	"sort"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	dbpkg "github.com/viettechno/vietgara-backend/internal/platform/db"
	"github.com/viettechno/vietgara-backend/internal/platform/db/pgtest"
)

// TestEveryTableIsClassifiedForRowLevelSecurity is the automated part of the
// RLS review (NFR-SE-03, Security Architecture 4): in the migrated schema
// every table either has row-level security enabled, forced (so the table
// owner is bound too) and at least one policy, or is listed in noRLS with
// the reason it holds no data of a single garage. A new table therefore
// fails this test until its author classifies it.
func TestEveryTableIsClassifiedForRowLevelSecurity(t *testing.T) {
	pg := pgtest.StartMigrated(t)

	rows, err := pg.Admin.QueryContext(t.Context(), `
		SELECT c.relname, c.relrowsecurity, c.relforcerowsecurity,
		       EXISTS (SELECT 1 FROM pg_policy p WHERE p.polrelid = c.oid)
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p') AND NOT c.relispartition
		ORDER BY c.relname`)
	require.NoError(t, err)

	defer func() { _ = rows.Close() }()

	var (
		tables     int
		violations []string
		unseen     = map[string]bool{}
	)

	for name := range noRLS {
		unseen[name] = true
	}

	for rows.Next() {
		var (
			name                       string
			enabled, forced, hasPolicy bool
		)

		require.NoError(t, rows.Scan(&name, &enabled, &forced, &hasPolicy))

		tables++

		delete(unseen, name)

		_, exempt := noRLS[name]
		protected := enabled && forced && hasPolicy

		switch {
		case exempt && enabled:
			violations = append(violations, name+": listed in noRLS but has row-level security; remove it from the list")
		case !exempt && !protected:
			violations = append(violations, name+": no forced row-level security with a policy, and not listed in noRLS")
		}
	}

	require.NoError(t, rows.Err())
	require.Positive(t, tables, "the migrated schema has tables")

	for name := range unseen {
		violations = append(violations, name+": listed in noRLS but not in the schema")
	}

	sort.Strings(violations)
	require.Empty(t, violations)
}

// noRLS lists the tables without row-level security, each with the reason.
// Everything a garage owns has a garage_id and a policy. What is left is
// either platform data or keyed by user, and read only by code that filters
// by the caller (see the security review report, finding SR-05).
var noRLS = map[string]string{ //nolint:gosec // G101 matches the table name credit_ledger, not a credential
	"users":                        "identity: looked up by e-mail at sign-in, before any session exists",
	"user_mfa":                     "identity: read at the second sign-in step, before any session exists; the TOTP seed is encrypted",
	"user_mfa_recovery_codes":      "identity: hashed codes, read at the second sign-in step",
	"platform_admins":              "platform configuration",
	"plans":                        "platform catalogue, the same for every garage",
	"contact_requests":             "platform scope: requests from the public website, written without any session and read by support from the database",
	"data_request_confirmations":   "no garage: public personal-data requests waiting for their e-mail link, known only by the address, written and consumed without any session",
	"platform_payment_settings":    "platform configuration",
	"platform_roles":               "platform scope, no garage: authorized by the platform_staff permissions (Release 8.1)",
	"platform_role_permissions":    "platform scope, like platform_roles",
	"platform_staff_groups":        "platform scope, like platform_roles",
	"platform_staff_group_members": "platform scope, like platform_roles; also read for every request to evaluate a user's platform access",
	"platform_staff_invitations":   "platform scope, like platform_roles; the invitee reads their own rows through the user-level RPCs",
	"subscriptions":                "keyed by the owner's user_id; read by the license module with the caller's id, and by platform admins and the expiry job across owners",
	"credit_ledger":                "keyed by the owner's user_id, like subscriptions",
	"subscription_events":          "keyed by the owner's user_id, like subscriptions; written by a trigger on subscriptions, read only through the platform statistics functions",
	"plan_payment_requests":        "keyed by the owner's user_id, like subscriptions",
	"outbox_events":                "system: written in the business transaction, read by the relay across garages; no API reads it",
	"processed_events":             "system: consumer de-duplication keys, no business data",
	"email_suppressions":           "system: addresses that bounced, across garages; written by the provider webhook, read by the notifier",
	"schema_migrations":            "migration bookkeeping; the application role has no grant",
}

// TestAuditLogIsReadableOnlyWithinItsGarage covers the audit_log policies: any
// scope may append, a SELECT sees only the scoped garage's entries, and the
// log cannot be rewritten.
func TestAuditLogIsReadableOnlyWithinItsGarage(t *testing.T) {
	pg := pgtest.StartMigrated(t)
	pool := pg.AppPool(t)
	manager := dbpkg.NewTxManager(pool)

	garageA, garageB := uuid.NewString(), uuid.NewString()

	count := func(scope dbpkg.Scope) (n int) {
		t.Helper()

		require.NoError(t, manager.WithTransaction(t.Context(), scope, func(ctx context.Context) error {
			return dbpkg.QuerierFromContext(ctx, pool).QueryRow(ctx, `SELECT count(*) FROM audit_log`).Scan(&n)
		}))

		return n
	}

	appendEntry := func(scope dbpkg.Scope, garage string) {
		t.Helper()

		require.NoError(t, manager.WithTransaction(t.Context(), scope, func(ctx context.Context) error {
			_, err := dbpkg.QuerierFromContext(ctx, pool).Exec(ctx, `
				INSERT INTO audit_log (garage_id, action, entity_type, entity_id)
				VALUES (NULLIF($1, '')::uuid, 'test.recorded', 'test', 'x')`, garage)

			return err
		}))
	}

	appendEntry(dbpkg.GarageScope(garageA), garageA)
	appendEntry(dbpkg.GarageScope(garageA), garageA)
	appendEntry(dbpkg.GarageScope(garageB), garageB)
	appendEntry(dbpkg.UserScope(uuid.NewString()), "")      // a platform event
	appendEntry(dbpkg.UserScope(uuid.NewString()), garageB) // a platform admin acting on a garage

	require.Equal(t, 2, count(dbpkg.GarageScope(garageA)))
	require.Equal(t, 2, count(dbpkg.GarageScope(garageB)))
	require.Zero(t, count(dbpkg.UserScope(uuid.NewString())), "no garage in scope, nothing readable")
	require.Zero(t, count(dbpkg.GarageScope(uuid.NewString())), "an unrelated garage sees nothing")

	forged := manager.WithTransaction(t.Context(), dbpkg.GarageScope(garageA), func(ctx context.Context) error {
		_, err := dbpkg.QuerierFromContext(ctx, pool).Exec(ctx, `
			INSERT INTO audit_log (garage_id, action, entity_type, entity_id)
			VALUES ($1::uuid, 'test.forged', 'test', 'x')`, garageB)

		return err
	})
	require.Error(t, forged, "a garage's session cannot write another garage's trail")

	err := manager.WithTransaction(t.Context(), dbpkg.GarageScope(garageA), func(ctx context.Context) error {
		_, err := dbpkg.QuerierFromContext(ctx, pool).Exec(ctx, `UPDATE audit_log SET action = 'tampered'`)

		return err
	})
	require.Error(t, err, "the application role cannot rewrite the log")

	err = manager.WithTransaction(t.Context(), dbpkg.GarageScope(garageA), func(ctx context.Context) error {
		_, err := dbpkg.QuerierFromContext(ctx, pool).Exec(ctx, `DELETE FROM audit_log`)

		return err
	})
	require.Error(t, err, "nor delete from it")
}
