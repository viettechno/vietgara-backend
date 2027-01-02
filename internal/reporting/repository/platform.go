// Package repository reads the platform figures of the admin dashboards
// through the statistics functions of migrations 132 and 133 (Releases 14.4 and 14.5, Database
// Design 6.3, LLD 13 PA7). The Reporting module owns no table.
package repository

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	platformdb "github.com/viettechno/vietgara-backend/internal/platform/db"
	"github.com/viettechno/vietgara-backend/internal/reporting/usecase"
)

// PlatformStats implements usecase.PlatformStatsReader.
type PlatformStats struct {
	pool *platformdb.Pool
	// testDomain is the domain of the test users, left out of every figure;
	// nil when there are none (production).
	testDomain *string
}

// NewPlatformStats reads over pool. testDomain is TEST_USERS_EMAIL_DOMAIN,
// empty when not set.
func NewPlatformStats(pool *platformdb.Pool, testDomain string) *PlatformStats {
	r := &PlatformStats{pool: pool}
	if testDomain != "" {
		r.testDomain = &testDomain
	}

	return r
}

// Signups implements usecase.PlatformStatsReader.
func (r *PlatformStats) Signups(ctx context.Context, period usecase.Period, from, to time.Time) ([]usecase.Bucket[usecase.SignupFigures], error) {
	return readBuckets(ctx, r, `SELECT * FROM platform_signup_stats($1, $2, $3, $4)`, period, from, to,
		func(rows pgx.Rows, b *usecase.Bucket[usecase.SignupFigures]) error {
			f := &b.Figures

			return rows.Scan(&b.Start, &f.NewUsers, &f.VerifiedUsers, &f.NewGarages, &f.ActivatedGarages)
		})
}

// Licenses implements usecase.PlatformStatsReader.
func (r *PlatformStats) Licenses(ctx context.Context, period usecase.Period, from, to time.Time) ([]usecase.Bucket[usecase.LicenseFigures], error) {
	return readBuckets(ctx, r, `SELECT * FROM platform_license_stats($1, $2, $3, $4)`, period, from, to,
		func(rows pgx.Rows, b *usecase.Bucket[usecase.LicenseFigures]) error {
			f := &b.Figures

			return rows.Scan(&b.Start, &f.NewTrials, &f.Conversions, &f.Upgrades, &f.Downgrades, &f.PastDue, &f.Suspended, &f.Cancelled)
		})
}

// Activity implements usecase.PlatformStatsReader.
func (r *PlatformStats) Activity(ctx context.Context, period usecase.Period, from, to time.Time) ([]usecase.Bucket[usecase.ActivityFigures], error) {
	return readBuckets(ctx, r, `SELECT * FROM platform_activity_stats($1, $2, $3, $4)`, period, from, to,
		func(rows pgx.Rows, b *usecase.Bucket[usecase.ActivityFigures]) error {
			f := &b.Figures

			return rows.Scan(&b.Start, &f.Quotes, &f.RepairOrders, &f.Settlements, &f.ActiveGarages, &f.ActiveUsers)
		})
}

// SubscriptionsNow implements usecase.PlatformStatsReader.
func (r *PlatformStats) SubscriptionsNow(ctx context.Context) ([]usecase.PlanSubscriptions, error) {
	q := platformdb.QuerierFromContext(ctx, r.pool)

	rows, err := q.Query(ctx, `SELECT * FROM platform_subscriptions_now($1)`, r.testDomain)
	if err != nil {
		return nil, err
	}

	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (usecase.PlanSubscriptions, error) {
		var s usecase.PlanSubscriptions

		return s, row.Scan(&s.PlanCode, &s.PlanName, &s.Status, &s.Count)
	})
}

// Funnel implements usecase.PlatformStatsReader.
func (r *PlatformStats) Funnel(ctx context.Context, from, to time.Time) (usecase.SignupFunnel, error) {
	q := platformdb.QuerierFromContext(ctx, r.pool)

	var f usecase.SignupFunnel

	err := q.QueryRow(ctx, `SELECT * FROM platform_signup_funnel($1, $2, $3)`, from, to, r.testDomain).
		Scan(&f.SignedUp, &f.Verified, &f.WithGarage, &f.WithTransaction, &f.Converted)

	return f, err
}

// GaragesAtRisk implements usecase.PlatformStatsReader.
func (r *PlatformStats) GaragesAtRisk(ctx context.Context, limit, offset int) ([]usecase.GarageAtRisk, int, error) {
	q := platformdb.QuerierFromContext(ctx, r.pool)

	var total int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM platform_garages_at_risk($1)`, r.testDomain).Scan(&total); err != nil {
		return nil, 0, err
	}

	rows, err := q.Query(ctx, `SELECT * FROM platform_garages_at_risk($1)
		ORDER BY period_end, garage_name, garage_id LIMIT $2 OFFSET $3`, r.testDomain, limit, offset)
	if err != nil {
		return nil, 0, err
	}

	garages, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (usecase.GarageAtRisk, error) {
		var (
			g      usecase.GarageAtRisk
			reason string
		)

		err := row.Scan(&g.GarageID, &g.GarageName, &g.OwnerName, &g.OwnerEmail, &g.PlanName, &g.SubscriptionStatus,
			&g.PeriodEnd, &g.GarageCreatedAt, &g.LastTransactionAt, &reason)
		g.Reason = usecase.GarageRisk(reason)

		return g, err
	})

	return garages, total, err
}

func readBuckets[F any](
	ctx context.Context, r *PlatformStats, query string, period usecase.Period, from, to time.Time,
	scan func(pgx.Rows, *usecase.Bucket[F]) error,
) ([]usecase.Bucket[F], error) {
	q := platformdb.QuerierFromContext(ctx, r.pool)

	rows, err := q.Query(ctx, query, string(period), from, to, r.testDomain)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []usecase.Bucket[F]

	for rows.Next() {
		var b usecase.Bucket[F]
		if err := scan(rows, &b); err != nil {
			return nil, err
		}

		out = append(out, b)
	}

	return out, rows.Err()
}
