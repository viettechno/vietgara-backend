package usecase

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/viettechno/vietgara-backend/internal/contactrequest/domain"
	"github.com/viettechno/vietgara-backend/internal/middleware"
	"github.com/viettechno/vietgara-backend/internal/platform/audit"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

// The staff side of the contact requests (G-34): platform staff with the
// contact_request permissions read them and mark them handled with a note;
// a request is deleted 12 months after it was sent (CS-05).

// AdminRepository reads, updates and purges the requests.
type AdminRepository interface {
	// List returns a page, newest first, the total matching status ("" for
	// every status) and how many are new.
	List(ctx context.Context, status domain.Status, limit, offset int) ([]*domain.Request, int, int, error)
	// Get returns domain.ErrNotFound when there is no such request.
	Get(ctx context.Context, id string) (*domain.Request, error)
	// Update returns the status and note the request had before, those of the
	// row version the update replaced; domain.ErrNotFound when there is no
	// such request.
	Update(ctx context.Context, id string, u domain.Update, actor string, now time.Time) (domain.Status, string, error)
	// Purge deletes the requests older than the retention period and returns
	// how many.
	Purge(ctx context.Context) (int, error)
}

// AuditLogger records a change in the audit log, in the request's
// transaction.
type AuditLogger interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Admin serves platform staff.
type Admin struct {
	repo  AdminRepository
	audit AuditLogger
	now   func() time.Time
}

// NewAdmin returns the staff side of the module.
func NewAdmin(repo AdminRepository, auditLog AuditLogger) *Admin {
	return &Admin{repo: repo, audit: auditLog, now: time.Now}
}

// Page is the list page.
type Page struct{ Page, PageSize int }

// ListResult is a page of requests.
type ListResult struct {
	Requests []*domain.Request
	Total    int
	NewCount int
}

// List lists the requests of a status ("" for every status).
func (a *Admin) List(ctx context.Context, status domain.Status, page Page) (ListResult, error) {
	list, total, newCount, err := a.repo.List(ctx, status, page.PageSize, (page.Page-1)*page.PageSize)
	if err != nil {
		return ListResult{}, apperror.Internal("list contact requests", err)
	}

	return ListResult{Requests: list, Total: total, NewCount: newCount}, nil
}

// auditState is what the audit log keeps of a request: its status and
// whether it has a note. Never the note's text, which often repeats the
// visitor's details and would outlive the request in the log (CS-05), nor
// what the visitor wrote.
type auditState struct {
	Status      domain.Status `json:"status"`
	HasNote     bool          `json:"hasNote"`
	NoteChanged bool          `json:"noteChanged,omitempty"`
}

// Update sets a request's status and note, and records the change.
func (a *Admin) Update(ctx context.Context, id string, u domain.Update) (*domain.Request, error) {
	if err := u.Validate(); err != nil {
		return nil, err
	}

	beforeStatus, beforeNote, err := a.repo.Update(ctx, id, u, middleware.UserID(ctx), a.now().UTC())
	if err != nil {
		return nil, notFound("update contact request", err)
	}

	after, err := a.repo.Get(ctx, id)
	if err != nil {
		return nil, notFound("read contact request", err)
	}

	if err := a.audit.Record(ctx, audit.Entry{
		Actor: middleware.UserID(ctx), Action: "contact_request.updated", EntityType: "contact_request", EntityID: after.ID,
		Before: auditState{Status: beforeStatus, HasNote: beforeNote != ""},
		After:  auditState{Status: after.Status, HasNote: after.Note != "", NoteChanged: after.Note != beforeNote},
		IP:     middleware.ClientIP(ctx),
	}); err != nil {
		return nil, apperror.Internal("audit contact request", err)
	}

	return after, nil
}

// Purge deletes the requests older than the retention period.
func (a *Admin) Purge(ctx context.Context) (int, error) {
	n, err := a.repo.Purge(ctx)
	if err != nil {
		return 0, apperror.Internal("purge contact requests", err)
	}

	return n, nil
}

// SchedulePurge purges once now and then every interval until ctx ends. It
// blocks: run it as a worker.
func (a *Admin) SchedulePurge(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		if n, err := a.Purge(ctx); err != nil && ctx.Err() == nil {
			slog.Error("contact requests: purge failed", "error", err)
		} else if n > 0 {
			slog.Info("contact requests: purged", "deleted", n)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func notFound(op string, err error) error {
	if errors.Is(err, domain.ErrNotFound) {
		return apperror.New(apperror.CodeNotFound, "contact request not found")
	}

	return apperror.Internal(op, err)
}
