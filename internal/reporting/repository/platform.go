// Package repository reads the platform figures of the admin dashboards
// through the statistics functions of migration 132 (Release 14.4, Database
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

			return rows.Scan(&b.Start, &f.NewUsers, &f.VerifiedUsers, &f.NewGarages)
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

			return rows.Scan(&b.Start, &f.Quotes, &f.RepairOrders, &f.Settlements, &f.ActiveGarages)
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
