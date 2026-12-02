package usecase

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
)

// ListBlockedPeriods returns the garage's holidays and closures, oldest start
// first; those already over only when includePast is set.
func (uc *UseCase) ListBlockedPeriods(ctx context.Context, garageID string, includePast bool) ([]domain.BlockedPeriod, error) {
	var endingAfter *time.Time

	if !includePast {
		now := uc.now()
		endingAfter = &now
	}

	out, err := uc.repo.ListBlocked(ctx, garageID, endingAfter)
	if err != nil {
		return nil, toAppError("list blocked periods", err)
	}

	return out, nil
}

// BlockedPeriodInput is the input of CreateBlockedPeriod.
type BlockedPeriodInput struct {
	GarageID string
	ActorID  string
	StartsAt time.Time
	EndsAt   time.Time
	Reason   string
}

// CreateBlockedPeriod adds a holiday or closure.
func (uc *UseCase) CreateBlockedPeriod(ctx context.Context, in BlockedPeriodInput) (*domain.BlockedPeriod, error) {
	p := &domain.BlockedPeriod{GarageID: in.GarageID, StartsAt: in.StartsAt, EndsAt: in.EndsAt, Reason: in.Reason}
	if err := p.Normalize(); err != nil {
		return nil, toAppError("create blocked period", err)
	}

	if err := uc.repo.CreateBlocked(ctx, p); err != nil {
		return nil, toAppError("create blocked period", err)
	}

	if err := uc.record(ctx, in.ActorID, in.GarageID, ActionBlockedCreated, entityBlocked, p.ID, nil, blockedAudit(p)); err != nil {
		return nil, err
	}

	return p, nil
}

// UpdateBlockedPeriodRequest is the input of UpdateBlockedPeriod; nil fields
// keep their value.
type UpdateBlockedPeriodRequest struct {
	GarageID string
	PeriodID string
	ActorID  string
	StartsAt *time.Time
	EndsAt   *time.Time
	Reason   *string
}

// UpdateBlockedPeriod changes the fields given.
func (uc *UseCase) UpdateBlockedPeriod(ctx context.Context, req UpdateBlockedPeriodRequest) (*domain.BlockedPeriod, error) {
	p, err := uc.findBlocked(ctx, req.GarageID, req.PeriodID)
	if err != nil {
		return nil, err
	}

	before := blockedAudit(p)

	if req.StartsAt != nil {
		p.StartsAt = *req.StartsAt
	}

	if req.EndsAt != nil {
		p.EndsAt = *req.EndsAt
	}

	if req.Reason != nil {
		p.Reason = *req.Reason
	}

	if err := p.Normalize(); err != nil {
		return nil, toAppError("update blocked period", err)
	}

	if err := uc.repo.UpdateBlocked(ctx, p); err != nil {
		return nil, toAppError("update blocked period", err)
	}

	if err := uc.record(ctx, req.ActorID, req.GarageID, ActionBlockedUpdated, entityBlocked, p.ID, before, blockedAudit(p)); err != nil {
		return nil, err
	}

	return p, nil
}

// DeleteBlockedPeriod removes a holiday or closure.
func (uc *UseCase) DeleteBlockedPeriod(ctx context.Context, garageID, periodID, actorID string) error {
	p, err := uc.findBlocked(ctx, garageID, periodID)
	if err != nil {
		return err
	}

	if err := uc.repo.DeleteBlocked(ctx, garageID, periodID); err != nil {
		return toAppError("delete blocked period", err)
	}

	return uc.record(ctx, actorID, garageID, ActionBlockedDeleted, entityBlocked, periodID, blockedAudit(p), nil)
}

func (uc *UseCase) findBlocked(ctx context.Context, garageID, periodID string) (*domain.BlockedPeriod, error) {
	if _, err := uuid.Parse(periodID); err != nil {
		return nil, toAppError("find blocked period", domain.ErrBlockedNotFound)
	}

	p, err := uc.repo.FindBlocked(ctx, garageID, periodID)
	if err != nil {
		return nil, toAppError("find blocked period", err)
	}

	return p, nil
}

func blockedAudit(p *domain.BlockedPeriod) map[string]any {
	return map[string]any{"starts_at": p.StartsAt, "ends_at": p.EndsAt, "reason": p.Reason}
}
