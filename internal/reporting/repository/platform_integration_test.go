//go:build integration

package repository_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platformdb "github.com/viettechno/vietgara-backend/internal/platform/db"
	"github.com/viettechno/vietgara-backend/internal/platform/db/pgtest"
	"github.com/viettechno/vietgara-backend/internal/reporting/repository"
	"github.com/viettechno/vietgara-backend/internal/reporting/usecase"
)

const (
	testDomain  = "blackbox.vietgara.test"
	trialPlan   = "00000000-0000-4000-8000-000000000001"
	starterPlan = "00000000-0000-4000-8000-000000000002"
	proPlan     = "00000000-0000-4000-8000-000000000003"
)

// vn is a wall-clock time in Vietnam (UTC+7).
func vn(month time.Month, day, hour, minute int) time.Time {
	return time.Date(2026, month, day, hour, minute, 0, 0, time.FixedZone("ICT", 7*3600))
}

func day(month time.Month, d int) time.Time { return time.Date(2026, month, d, 0, 0, 0, 0, time.UTC) }

// seed inserts rows as the superuser in replica mode, which skips the foreign
// keys and the triggers: the functions read only the columns set here.
func seed(t *testing.T, admin *sql.DB, statements ...func(*sql.Tx) error) {
	t.Helper()

	tx, err := admin.BeginTx(t.Context(), nil)
	require.NoError(t, err)

	_, err = tx.ExecContext(t.Context(), `SET LOCAL session_replication_role = replica`)
	require.NoError(t, err)

	for _, s := range statements {
		require.NoError(t, s(tx))
	}

	require.NoError(t, tx.Commit())
}

func user(id, email string, created time.Time) func(*sql.Tx) error {
	return func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), `INSERT INTO users (id, email, full_name, created_at, email_verified_at) VALUES ($1, $2, 'U', $3, $3)`, id, email, created)

		return err
	}
}

func garage(id, owner string, created time.Time) func(*sql.Tx) error {
	return func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), `INSERT INTO garages (id, user_id, name, created_at) VALUES ($1, $2, 'Gara', $3)`, id, owner, created)

		return err
	}
}

func subscription(id, owner, plan, status string, created time.Time) func(*sql.Tx) error {
	return func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), `INSERT INTO subscriptions (id, user_id, plan_id, status, current_period_start, current_period_end, created_at)
			VALUES ($1, $2, $3, $4, $5::timestamptz, $5::timestamptz + interval '90 days', $5::timestamptz)`, id, owner, plan, status, created)

		return err
	}
}

func planEvent(sub, owner, from, to string, at time.Time) func(*sql.Tx) error {
	return func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), `INSERT INTO subscription_events (subscription_id, user_id, kind, from_plan_id, to_plan_id, occurred_at)
			VALUES ($1, $2, 'plan', $3, $4, $5)`, sub, owner, from, to, at)

		return err
	}
}

func statusEvent(sub, owner, from, to string, at time.Time) func(*sql.Tx) error {
	return func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), `INSERT INTO subscription_events (subscription_id, user_id, kind, from_status, to_status, occurred_at)
			VALUES ($1, $2, 'status', $3, $4, $5)`, sub, owner, from, to, at)

		return err
	}
}

func document(table, garageID string, at time.Time) func(*sql.Tx) error {
	return func(tx *sql.Tx) error {
		var err error

		switch table {
		case "quotes":
			_, err = tx.ExecContext(context.Background(), `INSERT INTO quotes (garage_id, customer_id, vehicle_id, customer_name, vehicle_license_plate, number, created_at)
				VALUES ($1, $2, $2, 'C', '30A-12345', $3, $4)`, garageID, uuid.NewString(), uuid.NewString(), at)
		case "repair_orders":
			_, err = tx.ExecContext(context.Background(), `INSERT INTO repair_orders (garage_id, customer_id, vehicle_id, customer_name, vehicle_license_plate, number, created_at)
				VALUES ($1, $2, $2, 'C', '30A-12345', $3, $4)`, garageID, uuid.NewString(), uuid.NewString(), at)
		default:
			_, err = tx.ExecContext(context.Background(), `INSERT INTO settlements (garage_id, repair_order_id, customer_name, vehicle_license_plate, number, total_amount, created_at)
				VALUES ($1, $2, 'C', '30A-12345', $3, 100000, $4)`, garageID, uuid.NewString(), uuid.NewString(), at)
		}

		return err
	}
}

// TestPlatformStats runs the statistics functions of migration 132 on a real
// database: buckets in Vietnam time, every bucket returned, the test users and
// the platform staff left out, a conversion out of the trial plan, and counts
// across garages that the application role cannot read itself (LLD 13).
func TestPlatformStats(t *testing.T) {
	t.Parallel()

	pg := pgtest.StartMigrated(t)
	ctx := t.Context()

	ownerA, ownerB, tester, admin, staff := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	garageA, garageT, garageS := uuid.NewString(), uuid.NewString(), uuid.NewString()
	subA, subB, subT := uuid.NewString(), uuid.NewString(), uuid.NewString()

	seed(t, pg.Admin,
		// 01:00 on 27 October in Vietnam is still 26 October in UTC.
		user(ownerA, "a@gara.vn", vn(10, 27, 1, 0)),
		user(ownerB, "b@gara.vn", vn(10, 28, 0, 30)),
		user(tester, "owner.x@"+testDomain, vn(10, 27, 9, 0)),
		user(admin, "admin@vietgara.vn", vn(10, 27, 9, 0)),
		user(staff, "staff@vietgara.vn", vn(10, 27, 9, 0)),
		func(tx *sql.Tx) error {
			_, err := tx.ExecContext(context.Background(), `INSERT INTO platform_admins (user_id) VALUES ($1)`, admin)

			return err
		},
		func(tx *sql.Tx) error {
			_, err := tx.ExecContext(context.Background(), `INSERT INTO platform_staff_group_members (group_id, user_id) VALUES ($1, $2)`, uuid.NewString(), staff)

			return err
		},
		garage(garageA, ownerA, vn(10, 27, 2, 0)),
		garage(garageT, tester, vn(10, 27, 9, 0)),
		garage(garageS, staff, vn(10, 27, 9, 0)),
		subscription(subA, ownerA, starterPlan, "past_due", vn(10, 27, 2, 0)),
		subscription(subB, ownerB, proPlan, "active", vn(10, 28, 1, 0)),
		subscription(subT, tester, trialPlan, "trial", vn(10, 27, 9, 0)),
		planEvent(subA, ownerA, trialPlan, starterPlan, vn(10, 27, 20, 0)), // the conversion
		planEvent(subB, ownerB, starterPlan, proPlan, vn(10, 28, 2, 0)),    // an upgrade
		planEvent(subB, ownerB, proPlan, starterPlan, vn(10, 28, 3, 0)),    // a downgrade
		statusEvent(subA, ownerA, "active", "past_due", vn(10, 28, 4, 0)),
		planEvent(subT, tester, trialPlan, starterPlan, vn(10, 27, 20, 0)), // a test user: not counted
		document("quotes", garageA, vn(10, 27, 10, 0)),
		document("repair_orders", garageA, vn(10, 27, 11, 0)),
		document("settlements", garageA, vn(10, 28, 23, 30)),
		document("quotes", garageT, vn(10, 27, 10, 0)),
		document("quotes", garageS, vn(10, 27, 10, 0)),
		func(tx *sql.Tx) error { // a deleted quote: not counted
			_, err := tx.ExecContext(context.Background(), `INSERT INTO quotes (garage_id, customer_id, vehicle_id, customer_name, vehicle_license_plate, number, created_at, deleted_at)
				VALUES ($1, $2, $2, 'C', '30A-12345', 'deleted', $3, $3)`, garageA, uuid.NewString(), vn(10, 27, 12, 0))

			return err
		},
	)

	stats := repository.NewPlatformStats(pg.AppPool(t), testDomain)
	from, to := day(10, 26), day(10, 29)

	t.Run("signups", func(t *testing.T) {
		got, err := stats.Signups(ctx, usecase.PeriodDay, from, to)
		require.NoError(t, err)
		require.Len(t, got, 3)
		assert.Equal(t, day(10, 26), got[0].Start.UTC())
		assert.Equal(t, usecase.SignupFigures{}, got[0].Figures)
		assert.Equal(t, usecase.SignupFigures{NewUsers: 1, VerifiedUsers: 1, NewGarages: 1, ActivatedGarages: 1}, got[1].Figures)
		assert.Equal(t, usecase.SignupFigures{NewUsers: 1, VerifiedUsers: 1}, got[2].Figures)
	})

	t.Run("licenses", func(t *testing.T) {
		got, err := stats.Licenses(ctx, usecase.PeriodDay, from, to)
		require.NoError(t, err)
		require.Len(t, got, 3)
		assert.Equal(t, usecase.LicenseFigures{NewTrials: 1, Conversions: 1}, got[1].Figures)
		assert.Equal(t, usecase.LicenseFigures{NewTrials: 1, Upgrades: 1, Downgrades: 1, PastDue: 1}, got[2].Figures)
	})

	t.Run("activity", func(t *testing.T) {
		got, err := stats.Activity(ctx, usecase.PeriodDay, from, to)
		require.NoError(t, err)
		require.Len(t, got, 3)
		assert.Equal(t, usecase.ActivityFigures{Quotes: 1, RepairOrders: 1, ActiveGarages: 1}, got[1].Figures)
		assert.Equal(t, usecase.ActivityFigures{Settlements: 1, ActiveGarages: 1}, got[2].Figures)

		all, err := stats.Activity(ctx, usecase.PeriodAll, from, to)
		require.NoError(t, err)
		require.Len(t, all, 1)
		assert.Equal(t, usecase.ActivityFigures{Quotes: 1, RepairOrders: 1, Settlements: 1, ActiveGarages: 1}, all[0].Figures,
			"over the range a garage counts once")
	})

	t.Run("by month and year", func(t *testing.T) {
		months, err := stats.Signups(ctx, usecase.PeriodMonth, day(9, 15), day(11, 2))
		require.NoError(t, err)
		require.Len(t, months, 3)
		assert.Equal(t, day(10, 1), months[1].Start.UTC())
		assert.Equal(t, int32(2), months[1].Figures.NewUsers)

		years, err := stats.Signups(ctx, usecase.PeriodYear, day(1, 1), day(12, 31))
		require.NoError(t, err)
		require.Len(t, years, 1)
		assert.Equal(t, int32(2), years[0].Figures.NewUsers)
	})

	checkPeriodsAndFunnel(t, stats, from, to)

	t.Run("without a test domain the test user counts", func(t *testing.T) {
		got, err := repository.NewPlatformStats(pg.AppPool(t), "").Signups(ctx, usecase.PeriodAll, from, to)
		require.NoError(t, err)
		assert.Equal(t, int32(3), got[0].Figures.NewUsers)
	})

	t.Run("subscriptions now", func(t *testing.T) {
		got, err := stats.SubscriptionsNow(ctx)
		require.NoError(t, err)
		assert.ElementsMatch(t, []usecase.PlanSubscriptions{
			{PlanCode: "professional", PlanName: "Pro", Status: "active", Count: 1},
			{PlanCode: "starter", PlanName: "Starter", Status: "past_due", Count: 1},
		}, got)
	})

	t.Run("the application role cannot read the documents itself", func(t *testing.T) {
		var n int

		q := platformdb.QuerierFromContext(ctx, pg.AppPool(t))
		require.NoError(t, q.QueryRow(ctx, `SELECT count(*) FROM quotes`).Scan(&n))
		assert.Zero(t, n)
	})
}

// TestSubscriptionEventsTrigger checks that a change of status or plan is
// recorded in its transaction, and that the application role may not rewrite
// the history (LLD PA8, PA10).
func TestSubscriptionEventsTrigger(t *testing.T) {
	t.Parallel()

	pg := pgtest.StartMigrated(t)
	ctx := t.Context()

	owner, sub := uuid.NewString(), uuid.NewString()
	seed(t, pg.Admin, user(owner, "o@gara.vn", time.Now()), subscription(sub, owner, trialPlan, "trial", time.Now()))

	_, err := pg.Admin.ExecContext(ctx, `UPDATE subscriptions SET status = 'active', plan_id = $2 WHERE id = $1`, sub, starterPlan)
	require.NoError(t, err)

	_, err = pg.Admin.ExecContext(ctx, `UPDATE subscriptions SET auto_renew = false WHERE id = $1`, sub)
	require.NoError(t, err)

	rows, err := pg.Admin.QueryContext(ctx, `
		SELECT kind, COALESCE(from_status::text, ''), COALESCE(to_status::text, ''), COALESCE(from_plan_id::text, ''), COALESCE(to_plan_id::text, '')
		FROM subscription_events WHERE subscription_id = $1 ORDER BY kind`, sub)
	require.NoError(t, err)

	defer func() { _ = rows.Close() }()

	var got [][5]string

	for rows.Next() {
		var r [5]string
		require.NoError(t, rows.Scan(&r[0], &r[1], &r[2], &r[3], &r[4]))
		got = append(got, r)
	}

	require.NoError(t, rows.Err())
	assert.Equal(t, [][5]string{
		{"status", "trial", "active", "", ""},
		{"plan", "", "", trialPlan, starterPlan},
	}, got, "one row per change; a change of another column records nothing")

	app := platformdb.QuerierFromContext(ctx, pg.AppPool(t))

	_, err = app.Exec(ctx, `DELETE FROM subscription_events`)
	require.Error(t, err, "the history is append-only")

	_, err = app.Exec(ctx, `SELECT 1 FROM subscription_events`)
	require.Error(t, err, "the history is read only through the statistics functions")
}

// TestPlatformStatsInsights runs the functions of migration 133 that look at
// now: the active users and the garages at risk (LLD PA15, PA16).
func TestPlatformStatsInsights(t *testing.T) {
	t.Parallel()

	pg := pgtest.StartMigrated(t)
	ctx := t.Context()
	now := time.Now()
	ago := func(days int) time.Time { return now.AddDate(0, 0, -days) }

	ownerA, ownerB, ownerC, ownerD, ownerE, ownerF, ownerG, tester := uuid.NewString(), uuid.NewString(), uuid.NewString(),
		uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	technician, customer := uuid.NewString(), uuid.NewString()
	gA, gB, gC, gD, gE, gF, gG, gT := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(),
		uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()

	exec := func(query string, args ...any) func(*sql.Tx) error {
		return func(tx *sql.Tx) error {
			_, err := tx.ExecContext(context.Background(), query, args...)

			return err
		}
	}
	quote := func(garageID, by string, created time.Time, updatedBy string, updated time.Time) func(*sql.Tx) error {
		return exec(`INSERT INTO quotes (garage_id, customer_id, vehicle_id, customer_name, vehicle_license_plate, number,
			created_by, created_at, updated_by, updated_at) VALUES ($1, $2, $2, 'C', '30A-12345', $3, $4, $5, $6, $7)`,
			garageID, uuid.NewString(), uuid.NewString(), nullable(by), created, nullable(updatedBy), updated)
	}
	owned := func(owner, garageID, name string, created time.Time) []func(*sql.Tx) error {
		return []func(*sql.Tx) error{
			user(owner, owner[:8]+"@gara.vn", created),
			exec(`INSERT INTO garages (id, user_id, name, created_at) VALUES ($1, $2, $3, $4)`, garageID, owner, name, created),
			subscription(uuid.NewString(), owner, trialPlan, "trial", created),
		}
	}

	var rows []func(*sql.Tx) error

	rows = append(rows, owned(ownerA, gA, "A inactive", ago(30))...)
	rows = append(rows, owned(ownerB, gB, "B unused", ago(10))...)
	rows = append(rows, owned(ownerC, gC, "C new", ago(3))...)
	rows = append(rows, owned(ownerD, gD, "D busy", ago(30))...)
	rows = append(rows, owned(ownerE, gE, "E closed", ago(30))...)
	rows = append(rows, owned(ownerF, gF, "F cancelled", ago(30))...)
	rows = append(rows, owned(ownerG, gG, "G old hand", ago(60))...)
	rows = append(rows,
		user(tester, "t@"+testDomain, ago(30)),
		exec(`INSERT INTO garages (id, user_id, name, created_at) VALUES ($1, $2, 'T', $3)`, gT, tester, ago(30)),
		subscription(uuid.NewString(), tester, trialPlan, "trial", ago(30)),
		exec(`UPDATE garages SET status = 'inactive' WHERE id = $1`, gE),
		exec(`UPDATE subscriptions SET status = 'cancelled' WHERE user_id = $1`, ownerF),
		user(technician, "tech@gara.vn", ago(30)),
		user(customer, "khach@gmail.com", ago(30)),
		exec(`INSERT INTO garage_staff (garage_id, user_id) VALUES ($1, $2)`, gD, technician),
		// A: its one quote is 20 days old, last changed by its owner yesterday.
		quote(gA, ownerA, ago(20), ownerA, ago(1)),
		// D: its first quote, two days ago; the technician adds a line, a
		// customer books: only the owner and the technician worked.
		quote(gD, ownerD, ago(2), ownerD, ago(2)),
		exec(`INSERT INTO repair_order_lines (garage_id, repair_order_id, item_type, description, created_by, created_at, updated_at)
			VALUES ($1, $2, 'labor', 'Thay dầu', $3, $4, $4)`, gD, uuid.NewString(), technician, ago(1)),
		exec(`INSERT INTO bookings (garage_id, customer_id, status, source, starts_at, ends_at, job_ids, created_by, created_at, updated_at)
			VALUES ($1, $2, 'requested', 'public', $3, $3::timestamptz + interval '1 hour', ARRAY[$5::uuid], $4, $3, $3)`,
			gD, uuid.NewString(), ago(1), customer, uuid.NewString()),
		// G: an old quote and one yesterday: not activated this week.
		quote(gG, ownerG, ago(50), "", ago(50)),
		quote(gG, ownerG, ago(1), "", ago(1)),
	)
	seed(t, pg.Admin, rows...)

	stats := repository.NewPlatformStats(pg.AppPool(t), testDomain)
	tomorrow := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, time.UTC)
	week := tomorrow.AddDate(0, 0, -7)

	t.Run("active users are the garage's owner and staff", func(t *testing.T) {
		got, err := stats.Activity(ctx, usecase.PeriodAll, week, tomorrow)
		require.NoError(t, err)
		require.Len(t, got, 1)
		// ownerA (a change), ownerD, the technician and ownerG; not the customer.
		assert.Equal(t, int32(4), got[0].Figures.ActiveUsers)
	})

	t.Run("activated garages had no transaction before", func(t *testing.T) {
		got, err := stats.Signups(ctx, usecase.PeriodAll, week, tomorrow)
		require.NoError(t, err)
		assert.Equal(t, int32(1), got[0].Figures.ActivatedGarages, "D only")
	})

	t.Run("garages at risk", func(t *testing.T) {
		got, total, err := stats.GaragesAtRisk(ctx, 20, 0)
		require.NoError(t, err)
		assert.Equal(t, 2, total)
		require.Len(t, got, 2)
		// A's trial ends first (created 30 days ago), then B's (10 days ago).
		assert.Equal(t, gA, got[0].GarageID)
		assert.Equal(t, usecase.GarageRiskInactive, got[0].Reason)
		require.NotNil(t, got[0].LastTransactionAt)
		assert.WithinDuration(t, ago(20), *got[0].LastTransactionAt, time.Second)
		assert.Equal(t, "A inactive", got[0].GarageName)
		assert.Equal(t, ownerA[:8]+"@gara.vn", got[0].OwnerEmail)
		assert.Equal(t, "trial", got[0].SubscriptionStatus)
		assert.Equal(t, gB, got[1].GarageID)
		assert.Equal(t, usecase.GarageRiskNoTransactionYet, got[1].Reason)
		assert.Nil(t, got[1].LastTransactionAt)

		page, total, err := stats.GaragesAtRisk(ctx, 1, 1)
		require.NoError(t, err)
		assert.Equal(t, 2, total)
		require.Len(t, page, 1)
		assert.Equal(t, gB, page[0].GarageID)
	})
}

// nullable turns "" into NULL.
func nullable(s string) any {
	if s == "" {
		return nil
	}

	return s
}

// checkPeriodsAndFunnel reads the seed of TestPlatformStats by week, by an
// unknown period and as a funnel (migration 133, LLD PA13, PA14).
func checkPeriodsAndFunnel(t *testing.T, stats *repository.PlatformStats, from, to time.Time) {
	t.Helper()

	t.Run("by week", func(t *testing.T) {
		// 26 October 2026 is a Monday; a range from the Wednesday keeps the
		// week's start and counts only its part inside the range.
		weeks, err := stats.Signups(t.Context(), usecase.PeriodWeek, day(10, 26), day(11, 9))
		require.NoError(t, err)
		require.Len(t, weeks, 2)
		assert.Equal(t, day(10, 26), weeks[0].Start.UTC())
		assert.Equal(t, int32(2), weeks[0].Figures.NewUsers)

		cut, err := stats.Signups(t.Context(), usecase.PeriodWeek, day(10, 28), day(10, 29))
		require.NoError(t, err)
		require.Len(t, cut, 1)
		assert.Equal(t, day(10, 26), cut[0].Start.UTC())
		assert.Equal(t, int32(1), cut[0].Figures.NewUsers)
	})

	t.Run("the funnel follows the users of the range", func(t *testing.T) {
		// ownerA verified, has a garage with a transaction and converted;
		// ownerB verified and stopped there; the test user and staff are left out.
		got, err := stats.Funnel(t.Context(), from, to)
		require.NoError(t, err)
		assert.Equal(t, usecase.SignupFunnel{SignedUp: 2, Verified: 2, WithGarage: 1, WithTransaction: 1, Converted: 1}, got)
	})

	t.Run("an unknown period has no bucket", func(t *testing.T) {
		got, err := stats.Signups(t.Context(), usecase.Period("second"), from, to)
		require.NoError(t, err)
		assert.Empty(t, got)
	})
}
