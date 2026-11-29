package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/viettechno/vietgara-backend/internal/document/design"
	"github.com/viettechno/vietgara-backend/internal/document/printmodel"
	"github.com/viettechno/vietgara-backend/internal/document/usecase"
	platformdb "github.com/viettechno/vietgara-backend/internal/platform/db"
)

// PostgresTemplateStore implements usecase.TemplateStore (Release 13.2). The
// tables are garage-scoped by row-level security: every call runs in the
// garage's transaction.
type PostgresTemplateStore struct {
	pool *platformdb.Pool
}

// NewPostgresTemplateStore returns a PostgresTemplateStore on pool.
func NewPostgresTemplateStore(pool *platformdb.Pool) *PostgresTemplateStore {
	return &PostgresTemplateStore{pool: pool}
}

// selectTemplates reads templates with their newest version.
const selectTemplates = `
	SELECT t.id::text, t.document_type, t.paper_size, t.name, t.draft,
	       COALESCE(v.version, 0), v.created_at, t.active_version_id IS NOT NULL,
	       v.layout IS DISTINCT FROM t.draft, t.created_at, t.updated_at
	FROM print_templates t
	LEFT JOIN LATERAL (SELECT version, layout, created_at FROM print_template_versions
	                   WHERE garage_id = t.garage_id AND template_id = t.id
	                   ORDER BY version DESC LIMIT 1) v ON true
	WHERE t.garage_id = $1`

// ListTemplates returns the garage's templates by document type and paper.
func (s *PostgresTemplateStore) ListTemplates(ctx context.Context, garageID string) ([]usecase.PrintTemplate, error) {
	rows, err := platformdb.QuerierFromContext(ctx, s.pool).Query(ctx, selectTemplates+` ORDER BY t.document_type, t.paper_size`, garageID)
	if err != nil {
		return nil, fmt.Errorf("query print templates: %w", err)
	}
	defer rows.Close()

	var list []usecase.PrintTemplate

	for rows.Next() {
		t, err := scanTemplate(rows)
		if err != nil {
			return nil, err
		}

		list = append(list, t)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read print templates: %w", err)
	}

	return list, nil
}

// Template reads one template.
func (s *PostgresTemplateStore) Template(ctx context.Context, garageID, id string) (usecase.PrintTemplate, error) {
	return s.get(ctx, garageID, id)
}

func (s *PostgresTemplateStore) get(ctx context.Context, garageID, id string) (usecase.PrintTemplate, error) {
	if uuid.Validate(id) != nil {
		return usecase.PrintTemplate{}, usecase.ErrTemplateNotFound
	}

	t, err := scanTemplate(platformdb.QuerierFromContext(ctx, s.pool).QueryRow(ctx, selectTemplates+` AND t.id = $2`, garageID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return usecase.PrintTemplate{}, usecase.ErrTemplateNotFound
	}

	return t, err
}

// CreateTemplate saves a new template.
func (s *PostgresTemplateStore) CreateTemplate(ctx context.Context, garageID string, t usecase.PrintTemplate) (usecase.PrintTemplate, error) {
	draft, err := json.Marshal(t.Draft)
	if err != nil {
		return usecase.PrintTemplate{}, fmt.Errorf("encode draft: %w", err)
	}

	var id string

	err = platformdb.QuerierFromContext(ctx, s.pool).QueryRow(ctx, `
		INSERT INTO print_templates (garage_id, document_type, paper_size, name, draft)
		VALUES ($1, $2, $3, $4, $5) RETURNING id::text`,
		garageID, string(t.Type), string(t.Paper), t.Name, draft).Scan(&id)

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return usecase.PrintTemplate{}, usecase.ErrTemplateTaken
	}

	if err != nil {
		return usecase.PrintTemplate{}, fmt.Errorf("create print template: %w", err)
	}

	return s.get(ctx, garageID, id)
}

// UpdateTemplate replaces the name and the draft.
func (s *PostgresTemplateStore) UpdateTemplate(
	ctx context.Context, garageID, id, name string, draft design.Layout,
) (usecase.PrintTemplate, error) {
	if uuid.Validate(id) != nil {
		return usecase.PrintTemplate{}, usecase.ErrTemplateNotFound
	}

	data, err := json.Marshal(draft)
	if err != nil {
		return usecase.PrintTemplate{}, fmt.Errorf("encode draft: %w", err)
	}

	tag, err := platformdb.QuerierFromContext(ctx, s.pool).Exec(ctx,
		`UPDATE print_templates SET name = $3, draft = $4 WHERE garage_id = $1 AND id = $2`, garageID, id, name, data)
	if err != nil {
		return usecase.PrintTemplate{}, fmt.Errorf("update print template: %w", err)
	}

	if tag.RowsAffected() == 0 {
		return usecase.PrintTemplate{}, usecase.ErrTemplateNotFound
	}

	return s.get(ctx, garageID, id)
}

// PublishTemplate locks the template, copies its draft into the next version
// (or reuses the newest when the draft is that version) and makes it active.
// The lock comes first and the version is read after it, in its own
// statement, so two publishes at once get versions n and n+1.
func (s *PostgresTemplateStore) PublishTemplate(ctx context.Context, garageID, id string) (usecase.PrintTemplate, error) {
	if uuid.Validate(id) != nil {
		return usecase.PrintTemplate{}, usecase.ErrTemplateNotFound
	}

	q := platformdb.QuerierFromContext(ctx, s.pool)

	var found bool

	err := q.QueryRow(ctx, `SELECT true FROM print_templates WHERE garage_id = $1 AND id = $2 FOR UPDATE`, garageID, id).Scan(&found)
	if errors.Is(err, pgx.ErrNoRows) {
		return usecase.PrintTemplate{}, usecase.ErrTemplateNotFound
	}

	if err != nil {
		return usecase.PrintTemplate{}, fmt.Errorf("lock print template: %w", err)
	}

	_, err = q.Exec(ctx, `
		WITH t AS (SELECT id, draft FROM print_templates WHERE garage_id = $1 AND id = $2),
		     newest AS (SELECT v.id, v.version, v.layout FROM print_template_versions v, t
		                WHERE v.garage_id = $1 AND v.template_id = t.id ORDER BY v.version DESC LIMIT 1),
		     added AS (INSERT INTO print_template_versions (garage_id, template_id, version, layout)
		               SELECT $1, t.id, COALESCE((SELECT version FROM newest), 0) + 1, t.draft FROM t
		               WHERE NOT EXISTS (SELECT 1 FROM newest WHERE newest.layout = t.draft)
		               RETURNING id)
		UPDATE print_templates SET active_version_id = COALESCE((SELECT id FROM added), (SELECT id FROM newest))
		WHERE garage_id = $1 AND id = $2`, garageID, id)
	if err != nil {
		return usecase.PrintTemplate{}, fmt.Errorf("publish print template: %w", err)
	}

	return s.get(ctx, garageID, id)
}

// ResetTemplate makes no version active: the built-in template prints.
func (s *PostgresTemplateStore) ResetTemplate(ctx context.Context, garageID, id string) (usecase.PrintTemplate, error) {
	if uuid.Validate(id) != nil {
		return usecase.PrintTemplate{}, usecase.ErrTemplateNotFound
	}

	tag, err := platformdb.QuerierFromContext(ctx, s.pool).Exec(ctx,
		`UPDATE print_templates SET active_version_id = NULL WHERE garage_id = $1 AND id = $2`, garageID, id)
	if err != nil {
		return usecase.PrintTemplate{}, fmt.Errorf("reset print template: %w", err)
	}

	if tag.RowsAffected() == 0 {
		return usecase.PrintTemplate{}, usecase.ErrTemplateNotFound
	}

	return s.get(ctx, garageID, id)
}

// ActiveVersion returns the version new prints of a type on a paper use.
func (s *PostgresTemplateStore) ActiveVersion(
	ctx context.Context, garageID string, t printmodel.DocumentType, paper printmodel.Paper,
) (usecase.TemplateVersion, bool, error) {
	v, err := scanVersion(platformdb.QuerierFromContext(ctx, s.pool).QueryRow(ctx, `
		SELECT v.id::text, v.version, v.layout FROM print_templates t
		JOIN print_template_versions v ON v.garage_id = t.garage_id AND v.id = t.active_version_id
		WHERE t.garage_id = $1 AND t.document_type = $2 AND t.paper_size = $3`, garageID, string(t), string(paper)))
	if errors.Is(err, pgx.ErrNoRows) {
		return usecase.TemplateVersion{}, false, nil
	}

	if err != nil {
		return usecase.TemplateVersion{}, false, err
	}

	return v, true, nil
}

// Version reads a published version.
func (s *PostgresTemplateStore) Version(ctx context.Context, garageID, id string) (usecase.TemplateVersion, error) {
	if uuid.Validate(id) != nil {
		return usecase.TemplateVersion{}, usecase.ErrTemplateNotFound
	}

	v, err := scanVersion(platformdb.QuerierFromContext(ctx, s.pool).QueryRow(ctx,
		`SELECT id::text, version, layout FROM print_template_versions WHERE garage_id = $1 AND id = $2`, garageID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return usecase.TemplateVersion{}, usecase.ErrTemplateNotFound
	}

	return v, err
}

func scanVersion(row pgx.Row) (usecase.TemplateVersion, error) {
	var (
		v      usecase.TemplateVersion
		layout []byte
	)

	if err := row.Scan(&v.ID, &v.Version, &layout); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return usecase.TemplateVersion{}, err //nolint:wrapcheck // the callers test for it
		}

		return usecase.TemplateVersion{}, fmt.Errorf("read print template version: %w", err)
	}

	if err := json.Unmarshal(layout, &v.Layout); err != nil {
		return usecase.TemplateVersion{}, fmt.Errorf("decode print template version: %w", err)
	}

	return v, nil
}

func scanTemplate(row pgx.Row) (usecase.PrintTemplate, error) {
	var (
		t                  usecase.PrintTemplate
		documentType, size string
		draft              []byte
		publishedAt        *time.Time
	)

	err := row.Scan(&t.ID, &documentType, &size, &t.Name, &draft, &t.PublishedVersion, &publishedAt,
		&t.Active, &t.DraftChanged, &t.CreatedAt, &t.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return usecase.PrintTemplate{}, err //nolint:wrapcheck // the callers test for it
	}

	if err != nil {
		return usecase.PrintTemplate{}, fmt.Errorf("scan print template: %w", err)
	}

	if err := json.Unmarshal(draft, &t.Draft); err != nil {
		return usecase.PrintTemplate{}, fmt.Errorf("decode print template draft: %w", err)
	}

	t.Type, t.Paper = printmodel.DocumentType(documentType), printmodel.Paper(size)
	if publishedAt != nil {
		t.PublishedAt = *publishedAt
	}

	return t, nil
}
