package usecase_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/internal/booking/usecase"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

func blocked() *domain.BlockedPeriod {
	return &domain.BlockedPeriod{ID: periodID, GarageID: garageID, StartsAt: at(10, 0, 0), EndsAt: at(11, 0, 0), Reason: "Closed"}
}

func TestListBlockedPeriods(t *testing.T) {
	t.Parallel()

	uc, d := newUseCase(t)
	d.Repo.EXPECT().ListBlocked(mock.Anything, garageID, &now).Return([]domain.BlockedPeriod{*blocked()}, nil)

	got, err := uc.ListBlockedPeriods(t.Context(), garageID, false)
	require.NoError(t, err)
	assert.Len(t, got, 1)

	uc, d = newUseCase(t)
	d.Repo.EXPECT().ListBlocked(mock.Anything, garageID, (*time.Time)(nil)).Return(nil, nil)
	_, err = uc.ListBlockedPeriods(t.Context(), garageID, true)
	require.NoError(t, err)

	uc, d = newUseCase(t)
	d.Repo.EXPECT().ListBlocked(mock.Anything, garageID, mock.Anything).Return(nil, errBoom)
	_, err = uc.ListBlockedPeriods(t.Context(), garageID, false)
	requireApp(t, err, apperror.CodeInternal, "")
}

func TestCreateBlockedPeriod(t *testing.T) {
	t.Parallel()

	in := usecase.BlockedPeriodInput{GarageID: garageID, ActorID: actorID, StartsAt: at(10, 0, 0), EndsAt: at(11, 0, 0), Reason: " Closed "}

	uc, d := newUseCase(t)
	d.Repo.EXPECT().CreateBlocked(mock.Anything, mock.MatchedBy(func(p *domain.BlockedPeriod) bool { return p.Reason == "Closed" })).
		RunAndReturn(func(_ context.Context, p *domain.BlockedPeriod) error { p.ID = periodID; return nil })
	d.audited(usecase.ActionBlockedCreated)

	p, err := uc.CreateBlockedPeriod(t.Context(), in)
	require.NoError(t, err)
	assert.Equal(t, periodID, p.ID)

	uc, _ = newUseCase(t)
	bad := in
	bad.EndsAt = bad.StartsAt
	_, err = uc.CreateBlockedPeriod(t.Context(), bad)
	requireField(t, err, "period.endsAt")

	uc, d = newUseCase(t)
	d.Repo.EXPECT().CreateBlocked(mock.Anything, mock.Anything).Return(errBoom)

	_, err = uc.CreateBlockedPeriod(t.Context(), in)
	requireApp(t, err, apperror.CodeInternal, "")

	uc, d = newUseCase(t)
	d.Repo.EXPECT().CreateBlocked(mock.Anything, mock.Anything).Return(nil)
	d.Audit.EXPECT().Record(mock.Anything, mock.Anything).Return(errBoom)

	_, err = uc.CreateBlockedPeriod(t.Context(), in)
	requireApp(t, err, apperror.CodeInternal, "")
}

func TestUpdateBlockedPeriod(t *testing.T) {
	t.Parallel()

	reason, start, end := "Holiday", at(12, 0, 0), at(13, 0, 0)

	uc, d := newUseCase(t)
	d.Repo.EXPECT().FindBlocked(mock.Anything, garageID, periodID).Return(blocked(), nil)
	d.Repo.EXPECT().UpdateBlocked(mock.Anything, mock.MatchedBy(func(p *domain.BlockedPeriod) bool {
		return p.Reason == reason && p.StartsAt.Equal(start) && p.EndsAt.Equal(end)
	})).Return(nil)
	d.audited(usecase.ActionBlockedUpdated)

	p, err := uc.UpdateBlockedPeriod(t.Context(), usecase.UpdateBlockedPeriodRequest{
		GarageID: garageID, PeriodID: periodID, ActorID: actorID, StartsAt: &start, EndsAt: &end, Reason: &reason,
	})
	require.NoError(t, err)
	assert.Equal(t, reason, p.Reason)

	// Only the reason: the times stay.
	uc, d = newUseCase(t)
	d.Repo.EXPECT().FindBlocked(mock.Anything, garageID, periodID).Return(blocked(), nil)
	d.Repo.EXPECT().UpdateBlocked(mock.Anything, mock.MatchedBy(func(p *domain.BlockedPeriod) bool { return p.StartsAt.Equal(at(10, 0, 0)) })).Return(nil)
	d.audited(usecase.ActionBlockedUpdated)

	_, err = uc.UpdateBlockedPeriod(t.Context(), usecase.UpdateBlockedPeriodRequest{GarageID: garageID, PeriodID: periodID, ActorID: actorID, Reason: &reason})
	require.NoError(t, err)
}

func TestUpdateBlockedPeriodRefuses(t *testing.T) {
	t.Parallel()

	end := at(9, 0, 0)
	req := usecase.UpdateBlockedPeriodRequest{GarageID: garageID, PeriodID: periodID, ActorID: actorID}

	uc, d := newUseCase(t)
	d.Repo.EXPECT().FindBlocked(mock.Anything, garageID, periodID).Return(blocked(), nil)

	bad := req
	bad.EndsAt = &end
	_, err := uc.UpdateBlockedPeriod(t.Context(), bad)
	requireField(t, err, "period.endsAt")

	uc, d = newUseCase(t)
	d.Repo.EXPECT().FindBlocked(mock.Anything, garageID, periodID).Return(nil, domain.ErrBlockedNotFound)

	_, err = uc.UpdateBlockedPeriod(t.Context(), req)
	requireApp(t, err, apperror.CodeNotFound, "")

	uc, _ = newUseCase(t)
	missing := req
	missing.PeriodID = "not-an-id"
	_, err = uc.UpdateBlockedPeriod(t.Context(), missing)
	requireApp(t, err, apperror.CodeNotFound, "")

	uc, d = newUseCase(t)
	d.Repo.EXPECT().FindBlocked(mock.Anything, garageID, periodID).Return(blocked(), nil)
	d.Repo.EXPECT().UpdateBlocked(mock.Anything, mock.Anything).Return(errBoom)

	_, err = uc.UpdateBlockedPeriod(t.Context(), req)
	requireApp(t, err, apperror.CodeInternal, "")

	uc, d = newUseCase(t)
	d.Repo.EXPECT().FindBlocked(mock.Anything, garageID, periodID).Return(blocked(), nil)
	d.Repo.EXPECT().UpdateBlocked(mock.Anything, mock.Anything).Return(nil)
	d.Audit.EXPECT().Record(mock.Anything, mock.Anything).Return(errBoom)

	_, err = uc.UpdateBlockedPeriod(t.Context(), req)
	requireApp(t, err, apperror.CodeInternal, "")
}

func TestDeleteBlockedPeriod(t *testing.T) {
	t.Parallel()

	uc, d := newUseCase(t)
	d.Repo.EXPECT().FindBlocked(mock.Anything, garageID, periodID).Return(blocked(), nil)
	d.Repo.EXPECT().DeleteBlocked(mock.Anything, garageID, periodID).Return(nil)
	d.audited(usecase.ActionBlockedDeleted)
	require.NoError(t, uc.DeleteBlockedPeriod(t.Context(), garageID, periodID, actorID))

	uc, d = newUseCase(t)
	d.Repo.EXPECT().FindBlocked(mock.Anything, garageID, periodID).Return(nil, domain.ErrBlockedNotFound)
	requireApp(t, uc.DeleteBlockedPeriod(t.Context(), garageID, periodID, actorID), apperror.CodeNotFound, "")

	uc, d = newUseCase(t)
	d.Repo.EXPECT().FindBlocked(mock.Anything, garageID, periodID).Return(blocked(), nil)
	d.Repo.EXPECT().DeleteBlocked(mock.Anything, garageID, periodID).Return(errBoom)
	requireApp(t, uc.DeleteBlockedPeriod(t.Context(), garageID, periodID, actorID), apperror.CodeInternal, "")
}
