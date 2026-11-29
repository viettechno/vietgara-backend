// Package repository stores the contact requests on the shared Postgres pool
// (Database Design 11.6, the contact_requests table).
package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/viettechno/vietgara-backend/internal/contactrequest/domain"
	platformdb "github.com/viettechno/vietgara-backend/internal/platform/db"
)

// PostgresRepository implements usecase.Repository.
type PostgresRepository struct {
	pool *platformdb.Pool
}

// NewPostgresRepository returns a repository backed by pool.
func NewPostgresRepository(pool *platformdb.Pool) *PostgresRepository {
	return &PostgresRepository{pool: pool}
}

const insertRequest = `
	INSERT INTO contact_requests (id, name, garage_name, phone, email, message, locale, consent_at, source_ip_hash, user_agent, status)
	VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
	RETURNING created_at`

// Create inserts r and sets its creation time.
func (r *PostgresRepository) Create(ctx context.Context, req *domain.Request) error {
	q := platformdb.QuerierFromContext(ctx, r.pool)

	return q.QueryRow(ctx, insertRequest,
		req.ID, req.Name, nullable(req.GarageName), req.Phone, nullable(req.Email), nullable(req.Message), req.Locale,
		req.ConsentAt, req.SourceIPHash, nullable(req.UserAgent), string(req.Status),
	).Scan(&req.CreatedAt)
}

// CountSince counts the requests of one source created at or after since.
func (r *PostgresRepository) CountSince(ctx context.Context, sourceIPHash string, since time.Time) (int, error) {
	q := platformdb.QuerierFromContext(ctx, r.pool)

	var n int

	err := q.QueryRow(ctx, `SELECT count(*) FROM contact_requests WHERE source_ip_hash = $1 AND created_at >= $2`,
		sourceIPHash, since).Scan(&n)

	return n, err
}

func nullable(s string) *string {
	if s == "" {
		return nil
	}

	return &s
}

// selectRequests reads requests with the name of who last changed them.
const selectRequests = `
	SELECT c.id::text, c.name, COALESCE(c.garage_name, ''), c.phone, COALESCE(c.email, ''), COALESCE(c.message, ''),
	       c.locale, c.status, COALESCE(c.note, ''), COALESCE(u.full_name, ''), c.staff_updated_at, c.created_at
	FROM contact_requests c
	LEFT JOIN users u ON u.id = c.staff_updated_by`

// List returns a page of requests, newest first, the total matching status
// ("" for every status), and how many are new.
func (r *PostgresRepository) List(ctx context.Context, status domain.Status, limit, offset int) ([]*domain.Request, int, int, error) {
	q := platformdb.QuerierFromContext(ctx, r.pool)

	var total, newCount int

	err := q.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE $1 = '' OR status = $1), count(*) FILTER (WHERE status = 'new')
		FROM contact_requests`, string(status)).Scan(&total, &newCount)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("count contact requests: %w", err)
	}

	// A filter is written out only when given, so the planner can use the
	// (status, created_at) index.
	where, args := "", []any{limit, offset}
	if status != "" {
		where, args = "WHERE c.status = $3", append(args, string(status))
	}

	rows, err := q.Query(ctx, selectRequests+`
		`+where+`
		ORDER BY c.created_at DESC, c.id
		LIMIT $1 OFFSET $2`, args...)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("list contact requests: %w", err)
	}
	defer rows.Close()

	var list []*domain.Request

	for rows.Next() {
		req, err := scanRequest(rows)
		if err != nil {
			return nil, 0, 0, err
		}

		list = append(list, req)
	}

	if err := rows.Err(); err != nil {
		return nil, 0, 0, fmt.Errorf("read contact requests: %w", err)
	}

	return list, total, newCount, nil
}

// Get reads one request, before an update; ErrNotFound when there is none.
func (r *PostgresRepository) Get(ctx context.Context, id string) (*domain.Request, error) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return nil, domain.ErrNotFound
	}

	req, err := scanRequest(platformdb.QuerierFromContext(ctx, r.pool).QueryRow(ctx, selectRequests+` WHERE c.id = $1`, parsed.String()))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrNotFound
	}

	return req, err
}

// Update sets a request's status and, when given, its note, as changed by
// actor now, and returns the status and note it had: the row is locked while
// they are read, so a concurrent change cannot slip in between.
func (r *PostgresRepository) Update(
	ctx context.Context, id string, u domain.Update, actor string, now time.Time,
) (domain.Status, string, error) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return "", "", domain.ErrNotFound
	}

	var status, note string

	err = platformdb.QuerierFromContext(ctx, r.pool).QueryRow(ctx, `
		UPDATE contact_requests c
		SET status = $2, note = CASE WHEN $3 THEN NULLIF($4, '') ELSE c.note END,
		    staff_updated_by = NULLIF($5, '')::uuid, staff_updated_at = $6
		FROM (SELECT id, status, note FROM contact_requests WHERE id = $1 FOR UPDATE) old
		WHERE c.id = old.id
		RETURNING old.status, COALESCE(old.note, '')`,
		parsed.String(), string(u.Status), u.Note != nil, ptrValue(u.Note), actor, now).Scan(&status, &note)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", domain.ErrNotFound
	}

	if err != nil {
		return "", "", fmt.Errorf("update contact request: %w", err)
	}

	return domain.Status(status), note, nil
}

// Purge deletes the requests older than the retention period and returns how
// many; the database function fixes the period.
func (r *PostgresRepository) Purge(ctx context.Context) (int, error) {
	var n int

	if err := platformdb.QuerierFromContext(ctx, r.pool).QueryRow(ctx, `SELECT purge_contact_requests()`).Scan(&n); err != nil {
		return 0, fmt.Errorf("purge contact requests: %w", err)
	}

	return n, nil
}

func scanRequest(row pgx.Row) (*domain.Request, error) {
	var (
		req    domain.Request
		status string
	)

	err := row.Scan(&req.ID, &req.Name, &req.GarageName, &req.Phone, &req.Email, &req.Message,
		&req.Locale, &status, &req.Note, &req.UpdatedByName, &req.UpdatedAt, &req.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, err //nolint:wrapcheck // the callers test for it
	}

	if err != nil {
		return nil, fmt.Errorf("scan contact request: %w", err)
	}

	req.Status = domain.Status(status)

	return &req, nil
}

func ptrValue(s *string) string {
	if s == nil {
		return ""
	}

	return *s
}
