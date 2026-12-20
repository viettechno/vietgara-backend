package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/pkg/baytype"
)

const (
	bayNameIndex = "idx_bays_garage_name_unique"

	bayColumns = `id, garage_id, name, type, is_active, sort_order, created_at, updated_at`
)

func scanBay(row pgx.Row) (*domain.Bay, error) {
	var (
		b        domain.Bay
		bayClass string
	)

	if err := row.Scan(&b.ID, &b.GarageID, &b.Name, &bayClass, &b.IsActive, &b.SortOrder, &b.CreatedAt, &b.UpdatedAt); err != nil {
		return nil, err
	}

	b.Type = baytype.Type(bayClass)

	return &b, nil
}

//nolint:dupl // each resource has its own rows
func (r *PostgresRepository) queryBays(ctx context.Context, sql string, args ...any) ([]domain.Bay, error) {
	rows, err := r.q(ctx).Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("list bays: %w", err)
	}
	defer rows.Close()

	var out []domain.Bay

	for rows.Next() {
		b, err := scanBay(rows)
		if err != nil {
			return nil, fmt.Errorf("scan bay: %w", err)
		}

		out = append(out, *b)
	}

	return out, rows.Err()
}

// ListBays returns the garage's bays by sort order and name.
func (r *PostgresRepository) ListBays(ctx context.Context, garageID string, includeInactive bool) ([]domain.Bay, error) {
	return r.queryBays(ctx, `
		SELECT `+bayColumns+` FROM bays WHERE garage_id = $1 AND ($2 OR is_active)
		ORDER BY sort_order, lower(name), id`, garageID, includeInactive)
}

// ActiveBays returns the garage's active bays by sort order and name. With share
// it takes a shared lock on their rows: a bay cannot be deactivated while a
// booking is placed on it.
func (r *PostgresRepository) ActiveBays(ctx context.Context, garageID string, share bool) ([]domain.Bay, error) {
	sql := `SELECT ` + bayColumns + ` FROM bays WHERE garage_id = $1 AND is_active ORDER BY sort_order, lower(name), id`
	if share {
		sql += ` FOR SHARE`
	}

	return r.queryBays(ctx, sql, garageID)
}

// FindBay returns the bay, or domain.ErrBayNotFound.
func (r *PostgresRepository) FindBay(ctx context.Context, garageID, id string, forUpdate bool) (*domain.Bay, error) {
	sql := `SELECT ` + bayColumns + ` FROM bays WHERE garage_id = $1 AND id = $2`
	if forUpdate {
		sql += ` FOR UPDATE`
	}

	b, err := scanBay(r.q(ctx).QueryRow(ctx, sql, garageID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrBayNotFound
	}

	if err != nil {
		return nil, fmt.Errorf("find bay: %w", err)
	}

	return b, nil
}

func translateBay(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolation && pgErr.ConstraintName == bayNameIndex {
		return domain.ErrBayNameTaken
	}

	return err
}

// CreateBay inserts the bay and fills its times.
func (r *PostgresRepository) CreateBay(ctx context.Context, b *domain.Bay) error {
	err := r.q(ctx).QueryRow(ctx, `
		INSERT INTO bays (id, garage_id, name, type, is_active, sort_order) VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING created_at, updated_at`,
		b.ID, b.GarageID, b.Name, string(b.Type), b.IsActive, b.SortOrder).Scan(&b.CreatedAt, &b.UpdatedAt)
	if err != nil {
		return fmt.Errorf("create bay: %w", translateBay(err))
	}

	return nil
}

// SaveBay writes every mutable column of the bay.
func (r *PostgresRepository) SaveBay(ctx context.Context, b *domain.Bay) error {
	err := r.q(ctx).QueryRow(ctx, `
		UPDATE bays SET name = $3, type = $4, is_active = $5, sort_order = $6
		WHERE garage_id = $1 AND id = $2 RETURNING updated_at`,
		b.GarageID, b.ID, b.Name, string(b.Type), b.IsActive, b.SortOrder).Scan(&b.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrBayNotFound
	}

	if err != nil {
		return fmt.Errorf("save bay: %w", translateBay(err))
	}

	return nil
}

// FutureBookingIDsOfBay returns up to limit ids of the bookings on the bay that
// have not ended at now and are requested, confirmed or arrived, or unverified
// with a live hold, soonest first (R6).
func (r *PostgresRepository) FutureBookingIDsOfBay(ctx context.Context, garageID, bayID string, now time.Time, limit int) ([]string, error) {
	rows, err := r.q(ctx).Query(ctx, `
		SELECT id::text FROM bookings
		WHERE garage_id = $1 AND bay_id = $2 AND ends_at > $3
			AND (status IN ('requested', 'confirmed', 'arrived') OR (status = 'pending_verification' AND hold_expires_at > $3))
		ORDER BY starts_at, id LIMIT $4`, garageID, bayID, now, limit)
	if err != nil {
		return nil, fmt.Errorf("list bookings of bay: %w", err)
	}
	defer rows.Close()

	var ids []string

	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan booking of bay: %w", err)
		}

		ids = append(ids, id)
	}

	return ids, rows.Err()
}
