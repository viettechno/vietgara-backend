// Package repository implements the persistence layer of the Booking module on
// top of the shared Postgres pool. Every query filters on garage_id explicitly
// on top of row-level security, and none reads another module's tables: the
// customer and vehicle are referenced by id only.
package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/internal/booking/usecase"
	platformdb "github.com/viettechno/vietgara-backend/internal/platform/db"
)

const (
	pgUniqueViolation = "23505"
	slugIndex         = "idx_booking_settings_slug_unique"

	// heldStatuses are the statuses whose bookings hold a place of a slot; an
	// unverified booking holds one while its hold is live (LLD 12.3).
	heldStatuses = `(status IN ('requested', 'confirmed', 'arrived', 'converted')
		OR (status = 'pending_verification' AND hold_expires_at > $%d))`
)

// PostgresRepository implements usecase.Repository over the shared pgx pool.
type PostgresRepository struct {
	pool *platformdb.Pool
}

// NewPostgresRepository returns a booking repository backed by pool.
func NewPostgresRepository(pool *platformdb.Pool) *PostgresRepository {
	return &PostgresRepository{pool: pool}
}

func (r *PostgresRepository) q(ctx context.Context) platformdb.Querier {
	return platformdb.QuerierFromContext(ctx, r.pool)
}

// GetSettings returns the garage's settings, the defaults when it has none.
func (r *PostgresRepository) GetSettings(ctx context.Context, garageID string) (domain.Settings, error) {
	s := domain.DefaultSettings(garageID)

	var (
		slug  *string
		hours []byte
	)

	err := r.q(ctx).QueryRow(ctx, `
		SELECT enabled, slug, working_hours, slot_minutes, capacity_per_slot, min_lead_minutes, max_advance_days,
			cancel_window_minutes, auto_confirm, manual_after_no_shows, show_reference_prices
		FROM booking_settings WHERE garage_id = $1`, garageID).
		Scan(&s.Enabled, &slug, &hours, &s.SlotMinutes, &s.CapacityPerSlot, &s.MinLeadMinutes, &s.MaxAdvanceDays,
			&s.CancelWindowMinutes, &s.AutoConfirm, &s.ManualAfterNoShows, &s.ShowReferencePrices)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.DefaultSettings(garageID), nil
	}

	if err != nil {
		return domain.Settings{}, fmt.Errorf("read booking settings: %w", err)
	}

	if slug != nil {
		s.Slug = *slug
	}

	if err := json.Unmarshal(hours, &s.WorkingHours); err != nil {
		return domain.Settings{}, fmt.Errorf("read booking working hours: %w", err)
	}

	return s, nil
}

// SaveSettings inserts or replaces the garage's settings.
func (r *PostgresRepository) SaveSettings(ctx context.Context, s domain.Settings) error {
	hours, err := json.Marshal(s.WorkingHours)
	if err != nil {
		return fmt.Errorf("write booking working hours: %w", err)
	}

	var slug *string
	if s.Slug != "" {
		slug = &s.Slug
	}

	_, err = r.q(ctx).Exec(ctx, `
		INSERT INTO booking_settings (garage_id, enabled, slug, working_hours, slot_minutes, capacity_per_slot,
			min_lead_minutes, max_advance_days, cancel_window_minutes, auto_confirm, manual_after_no_shows, show_reference_prices)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		ON CONFLICT (garage_id) DO UPDATE SET enabled = EXCLUDED.enabled, slug = EXCLUDED.slug,
			working_hours = EXCLUDED.working_hours, slot_minutes = EXCLUDED.slot_minutes,
			capacity_per_slot = EXCLUDED.capacity_per_slot, min_lead_minutes = EXCLUDED.min_lead_minutes,
			max_advance_days = EXCLUDED.max_advance_days, cancel_window_minutes = EXCLUDED.cancel_window_minutes,
			auto_confirm = EXCLUDED.auto_confirm, manual_after_no_shows = EXCLUDED.manual_after_no_shows,
			show_reference_prices = EXCLUDED.show_reference_prices`,
		s.GarageID, s.Enabled, slug, hours, s.SlotMinutes, s.CapacityPerSlot, s.MinLeadMinutes, s.MaxAdvanceDays,
		s.CancelWindowMinutes, s.AutoConfirm, s.ManualAfterNoShows, s.ShowReferencePrices)

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolation && pgErr.ConstraintName == slugIndex {
		return domain.ErrSlugTaken
	}

	if err != nil {
		return fmt.Errorf("save booking settings: %w", err)
	}

	return nil
}

const blockedColumns = `id, garage_id, starts_at, ends_at, reason, created_at, updated_at`

func scanBlocked(row pgx.Row) (*domain.BlockedPeriod, error) {
	var p domain.BlockedPeriod

	if err := row.Scan(&p.ID, &p.GarageID, &p.StartsAt, &p.EndsAt, &p.Reason, &p.CreatedAt, &p.UpdatedAt); err != nil {
		return nil, err
	}

	p.StartsAt, p.EndsAt = p.StartsAt.UTC(), p.EndsAt.UTC()

	return &p, nil
}

//nolint:dupl // each resource has its own rows
func (r *PostgresRepository) queryBlocked(ctx context.Context, sql string, args ...any) ([]domain.BlockedPeriod, error) {
	rows, err := r.q(ctx).Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("list blocked periods: %w", err)
	}
	defer rows.Close()

	var out []domain.BlockedPeriod

	for rows.Next() {
		p, err := scanBlocked(rows)
		if err != nil {
			return nil, fmt.Errorf("scan blocked period: %w", err)
		}

		out = append(out, *p)
	}

	return out, rows.Err()
}

// ListBlocked returns the garage's blocked periods, oldest start first.
func (r *PostgresRepository) ListBlocked(ctx context.Context, garageID string, endingAfter *time.Time) ([]domain.BlockedPeriod, error) {
	return r.queryBlocked(ctx, `
		SELECT `+blockedColumns+` FROM booking_blocked_periods
		WHERE garage_id = $1 AND ($2::timestamptz IS NULL OR ends_at > $2)
		ORDER BY starts_at, id`, garageID, endingAfter)
}

// BlockedOverlapping returns the blocked periods that overlap [from, to).
func (r *PostgresRepository) BlockedOverlapping(ctx context.Context, garageID string, from, to time.Time) ([]domain.BlockedPeriod, error) {
	return r.queryBlocked(ctx, `
		SELECT `+blockedColumns+` FROM booking_blocked_periods
		WHERE garage_id = $1 AND starts_at < $3 AND ends_at > $2
		ORDER BY starts_at, id`, garageID, from, to)
}

// FindBlocked returns one period, or domain.ErrBlockedNotFound.
func (r *PostgresRepository) FindBlocked(ctx context.Context, garageID, id string) (*domain.BlockedPeriod, error) {
	p, err := scanBlocked(r.q(ctx).QueryRow(ctx,
		`SELECT `+blockedColumns+` FROM booking_blocked_periods WHERE garage_id = $1 AND id = $2`, garageID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrBlockedNotFound
	}

	if err != nil {
		return nil, fmt.Errorf("find blocked period: %w", err)
	}

	return p, nil
}

// CreateBlocked inserts the period and fills its id and times.
func (r *PostgresRepository) CreateBlocked(ctx context.Context, p *domain.BlockedPeriod) error {
	err := r.q(ctx).QueryRow(ctx, `
		INSERT INTO booking_blocked_periods (garage_id, starts_at, ends_at, reason)
		VALUES ($1, $2, $3, $4) RETURNING id, created_at, updated_at`,
		p.GarageID, p.StartsAt, p.EndsAt, p.Reason).Scan(&p.ID, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return fmt.Errorf("create blocked period: %w", err)
	}

	return nil
}

// UpdateBlocked replaces the period's start, end and reason.
func (r *PostgresRepository) UpdateBlocked(ctx context.Context, p *domain.BlockedPeriod) error {
	err := r.q(ctx).QueryRow(ctx, `
		UPDATE booking_blocked_periods SET starts_at = $3, ends_at = $4, reason = $5
		WHERE garage_id = $1 AND id = $2 RETURNING updated_at`,
		p.GarageID, p.ID, p.StartsAt, p.EndsAt, p.Reason).Scan(&p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrBlockedNotFound
	}

	if err != nil {
		return fmt.Errorf("update blocked period: %w", err)
	}

	return nil
}

// DeleteBlocked removes the period, or returns domain.ErrBlockedNotFound.
func (r *PostgresRepository) DeleteBlocked(ctx context.Context, garageID, id string) error {
	tag, err := r.q(ctx).Exec(ctx, `DELETE FROM booking_blocked_periods WHERE garage_id = $1 AND id = $2`, garageID, id)
	if err != nil {
		return fmt.Errorf("delete blocked period: %w", err)
	}

	if tag.RowsAffected() == 0 {
		return domain.ErrBlockedNotFound
	}

	return nil
}

var _ usecase.Repository = (*PostgresRepository)(nil)
