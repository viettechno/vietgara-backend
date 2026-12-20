package usecase

import (
	"context"

	"github.com/google/uuid"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/pkg/baytype"
)

// bayAudit is what the audit entry of a bay keeps of it.
func bayAudit(b *domain.Bay) map[string]any {
	return map[string]any{"name": b.Name, "type": b.Type, "is_active": b.IsActive, "sort_order": b.SortOrder}
}

// ListBays returns the garage's bays by sort order and name (Release 14.3);
// inactive ones only when asked.
func (uc *UseCase) ListBays(ctx context.Context, garageID string, includeInactive bool) ([]domain.Bay, error) {
	bays, err := uc.repo.ListBays(ctx, garageID, includeInactive)
	if err != nil {
		return nil, toAppError("list bays", err)
	}

	return bays, nil
}

// BayInput is a new bay.
type BayInput struct {
	GarageID  string
	ActorID   string
	Name      string
	Type      baytype.Type
	SortOrder int
}

// CreateBay adds an active bay to the garage. The first one turns resources on:
// from then on a booking lasts as long as its jobs and holds a bay (R3, R8).
func (uc *UseCase) CreateBay(ctx context.Context, in BayInput) (*domain.Bay, error) {
	b := &domain.Bay{
		ID: uuid.NewString(), GarageID: in.GarageID, Name: in.Name, Type: in.Type, IsActive: true, SortOrder: in.SortOrder,
	}

	if err := b.Normalize(); err != nil {
		return nil, toAppError("create bay", err)
	}

	if err := uc.repo.CreateBay(ctx, b); err != nil {
		return nil, toAppError("create bay", err)
	}

	if err := uc.record(ctx, in.ActorID, in.GarageID, ActionBayCreated, entityBay, b.ID, nil, bayAudit(b)); err != nil {
		return nil, err
	}

	return b, nil
}

// BayFields are the fields of a bay a request changes; nil fields stay as they
// are.
type BayFields struct {
	Name      *string
	Type      *baytype.Type
	IsActive  *bool
	SortOrder *int
}

// UpdateBayRequest is the input of UpdateBay.
type UpdateBayRequest struct {
	GarageID string
	BayID    string
	ActorID  string
	Fields   BayFields
}

// UpdateBay changes a bay. Deactivating it, or changing its type, while it has
// future bookings is refused with BAY_IN_USE and the list of up to 20 of them (R6):
// staff move them first. The bay row is locked, so a booking that is placed on it
// at the same time (which holds a shared lock on the bays) either comes first and
// is seen here, or waits and finds the bay deactivated.
func (uc *UseCase) UpdateBay(ctx context.Context, req UpdateBayRequest) (*domain.Bay, error) {
	if _, err := uuid.Parse(req.BayID); err != nil {
		return nil, toAppError("update bay", domain.ErrBayNotFound)
	}

	b, err := uc.repo.FindBay(ctx, req.GarageID, req.BayID, true)
	if err != nil {
		return nil, toAppError("update bay", err)
	}

	before := bayAudit(b)
	wasActive, wasType := b.IsActive, b.Type

	applyBayFields(b, req.Fields)

	if err := b.Normalize(); err != nil {
		return nil, toAppError("update bay", err)
	}

	if (wasActive && !b.IsActive) || (wasType != b.Type && b.IsActive) {
		if err := uc.checkBayFree(ctx, b); err != nil {
			return nil, toAppError("update bay", err)
		}
	}

	if err := uc.repo.SaveBay(ctx, b); err != nil {
		return nil, toAppError("update bay", err)
	}

	if err := uc.record(ctx, req.ActorID, req.GarageID, ActionBayUpdated, entityBay, b.ID, before, bayAudit(b)); err != nil {
		return nil, err
	}

	return b, nil
}

func applyBayFields(b *domain.Bay, f BayFields) {
	if f.Name != nil {
		b.Name = *f.Name
	}

	if f.Type != nil {
		b.Type = *f.Type
	}

	if f.IsActive != nil {
		b.IsActive = *f.IsActive
	}

	if f.SortOrder != nil {
		b.SortOrder = *f.SortOrder
	}
}

// checkBayFree refuses a change that would leave future bookings on a bay of
// another type, or on an inactive bay: it returns *domain.BayInUseError.
func (uc *UseCase) checkBayFree(ctx context.Context, b *domain.Bay) error {
	ids, err := uc.repo.FutureBookingIDsOfBay(ctx, b.GarageID, b.ID, uc.now(), domain.MaxBayInUseListed)
	if err != nil {
		return err
	}

	if len(ids) > 0 {
		return &domain.BayInUseError{BookingIDs: ids}
	}

	return nil
}
