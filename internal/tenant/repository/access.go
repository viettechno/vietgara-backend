package repository

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/viettechno/vietgara-backend/internal/platform/access"
	platformdb "github.com/viettechno/vietgara-backend/internal/platform/db"
)

// PostgresAccessReader implements access.Reader: a user's access to a
// garage, read on every request (Security Architecture Section 3.2).
type PostgresAccessReader struct {
	pool *platformdb.Pool
}

// NewPostgresAccessReader returns an access reader backed by pool.
func NewPostgresAccessReader(pool *platformdb.Pool) *PostgresAccessReader {
	return &PostgresAccessReader{pool: pool}
}

// GarageAccess returns what userID may do in garageID, or
// access.ErrNoMembership when it neither owns the garage nor is an active
// member (or cannot see it at all).
func (r *PostgresAccessReader) GarageAccess(ctx context.Context, garageID, userID string) (*access.Access, error) {
	q := platformdb.QuerierFromContext(ctx, r.pool)

	var (
		ownerID     string
		active      bool
		staffStatus *string
		permissions []string
	)

	err := q.QueryRow(ctx, `
		SELECT g.user_id, g.status = 'active', s.status::text,
			COALESCE(array_agg(DISTINCT rp.permission::text) FILTER (WHERE rp.permission IS NOT NULL), '{}')
		FROM garages g
		LEFT JOIN garage_staff s ON s.garage_id = g.id AND s.user_id = $2
		LEFT JOIN staff_group_members m ON m.staff_id = s.id
		LEFT JOIN staff_groups sg ON sg.id = m.group_id
		LEFT JOIN role_permissions rp ON rp.role_id = sg.role_id
		WHERE g.id = $1
		GROUP BY g.id, s.status`, garageID, userID,
	).Scan(&ownerID, &active, &staffStatus, &permissions)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, access.ErrNoMembership
	}

	if err != nil {
		return nil, err
	}

	result := &access.Access{
		GarageID: garageID, UserID: userID, OwnerUserID: ownerID,
		Owner: ownerID == userID, Active: active,
	}

	if result.Owner {
		return result, nil
	}

	if staffStatus == nil || *staffStatus != "active" {
		return nil, access.ErrNoMembership
	}

	result.Permissions = toPermissions(permissions)

	return result, nil
}

// LockOwnerUsage takes a transaction-scoped advisory lock keyed by the owner.
func (r *PostgresAccessReader) LockOwnerUsage(ctx context.Context, ownerUserID string) error {
	_, err := platformdb.QuerierFromContext(ctx, r.pool).Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended('plan-usage:' || $1::text, 0))`, ownerUserID)

	return err
}

// OwnerUsage counts the owner's active garages and staff (distinct
// non-owner members and live pending invitees) across all their garages,
// through the owner_usage() function (it sees past the caller's RLS scope).
func (r *PostgresAccessReader) OwnerUsage(ctx context.Context, ownerUserID string) (garages, staff int, err error) {
	q := platformdb.QuerierFromContext(ctx, r.pool)
	err = q.QueryRow(ctx, `SELECT garages, staff FROM owner_usage($1)`, ownerUserID).Scan(&garages, &staff)

	return garages, staff, err
}

// OwnerGarageIDs lists every garage of the owner, active or not, through the
// owner_garage_ids() function (it sees past the caller's RLS scope).
func (r *PostgresAccessReader) OwnerGarageIDs(ctx context.Context, ownerUserID string) ([]string, error) {
	rows, err := platformdb.QuerierFromContext(ctx, r.pool).Query(ctx, `SELECT owner_garage_ids($1)`, ownerUserID)
	if err != nil {
		return nil, err
	}

	defer rows.Close()

	var ids []string

	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}

		ids = append(ids, id)
	}

	return ids, rows.Err()
}
