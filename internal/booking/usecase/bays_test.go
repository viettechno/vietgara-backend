package usecase_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/internal/booking/usecase"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
	"github.com/viettechno/vietgara-backend/pkg/baytype"
)

func TestListBays(t *testing.T) {
	t.Parallel()

	uc, d := newUseCase(t)
	d.Repo.EXPECT().ListBays(mock.Anything, garageID, true).Return(garageBays(), nil)

	got, err := uc.ListBays(t.Context(), garageID, true)
	require.NoError(t, err)
	assert.Len(t, got, 3)

	d.Repo.EXPECT().ListBays(mock.Anything, garageID, false).Return(nil, errBoom)

	_, err = uc.ListBays(t.Context(), garageID, false)
	requireApp(t, err, apperror.CodeInternal, "")
}

func TestCreateBay(t *testing.T) {
	t.Parallel()

	in := usecase.BayInput{GarageID: garageID, ActorID: actorID, Name: "  Lift 3 ", Type: baytype.Lift, SortOrder: 3}

	uc, d := newUseCase(t)
	d.Repo.EXPECT().CreateBay(mock.Anything, mock.MatchedBy(func(b *domain.Bay) bool {
		return b.Name == "Lift 3" && b.Type == baytype.Lift && b.IsActive && b.SortOrder == 3 && b.GarageID == garageID && b.ID != ""
	})).Return(nil)
	d.audited(usecase.ActionBayCreated)

	got, err := uc.CreateBay(t.Context(), in)
	require.NoError(t, err)
	assert.Equal(t, "Lift 3", got.Name)

	t.Run("refusals", func(t *testing.T) {
		t.Parallel()

		uc, _ := newUseCase(t)
		bad := in
		bad.Name = " "

		_, err := uc.CreateBay(t.Context(), bad)
		requireField(t, err, "bay.name")

		uc, d := newUseCase(t)
		d.Repo.EXPECT().CreateBay(mock.Anything, mock.Anything).Return(domain.ErrBayNameTaken)

		_, err = uc.CreateBay(t.Context(), in)
		requireApp(t, err, apperror.CodeAlreadyExists, "")
		assert.Equal(t, []apperror.FieldViolation{{Field: "bay.name", Issue: apperror.IssueTaken}}, asApp(t, err).Details)
	})

	t.Run("an audit failure", func(t *testing.T) {
		t.Parallel()

		uc, d := newUseCaseStrictEvents(t)
		d.Repo.EXPECT().CreateBay(mock.Anything, mock.Anything).Return(nil)
		d.Audit.EXPECT().Record(mock.Anything, mock.Anything).Return(errBoom)

		_, err := uc.CreateBay(t.Context(), in)
		require.ErrorIs(t, err, errBoom)
	})
}

func TestUpdateBay(t *testing.T) {
	t.Parallel()

	bay := func() *domain.Bay {
		b := garageBays()[0]

		return &b
	}
	req := func(f usecase.BayFields) usecase.UpdateBayRequest {
		return usecase.UpdateBayRequest{GarageID: garageID, BayID: liftA, ActorID: actorID, Fields: f}
	}

	t.Run("renames and reorders", func(t *testing.T) {
		t.Parallel()

		uc, d := newUseCase(t)
		d.Repo.EXPECT().FindBay(mock.Anything, garageID, liftA, true).Return(bay(), nil)
		d.Repo.EXPECT().SaveBay(mock.Anything, mock.MatchedBy(func(b *domain.Bay) bool {
			return b.Name == "Front lift" && b.SortOrder == 1 && b.IsActive
		})).Return(nil)
		d.audited(usecase.ActionBayUpdated)

		got, err := uc.UpdateBay(t.Context(), req(usecase.BayFields{Name: new("Front lift"), SortOrder: new(1)}))
		require.NoError(t, err)
		assert.Equal(t, "Front lift", got.Name)
	})

	t.Run("deactivates a bay with no future booking", func(t *testing.T) {
		t.Parallel()

		uc, d := newUseCase(t)
		d.Repo.EXPECT().FindBay(mock.Anything, garageID, liftA, true).Return(bay(), nil)
		d.Repo.EXPECT().FutureBookingIDsOfBay(mock.Anything, garageID, liftA, is(now), domain.MaxBayInUseListed).Return(nil, nil)
		d.Repo.EXPECT().SaveBay(mock.Anything, mock.MatchedBy(func(b *domain.Bay) bool { return !b.IsActive })).Return(nil)
		d.audited(usecase.ActionBayUpdated)

		_, err := uc.UpdateBay(t.Context(), req(usecase.BayFields{IsActive: new(false)}))
		require.NoError(t, err)
	})

	t.Run("refuses to deactivate a bay in use and lists its bookings", func(t *testing.T) {
		t.Parallel()

		uc, d := newUseCase(t)
		d.Repo.EXPECT().FindBay(mock.Anything, garageID, liftA, true).Return(bay(), nil)
		d.Repo.EXPECT().FutureBookingIDsOfBay(mock.Anything, garageID, liftA, is(now), domain.MaxBayInUseListed).
			Return([]string{otherBook, otherBook2}, nil)

		_, err := uc.UpdateBay(t.Context(), req(usecase.BayFields{IsActive: new(false)}))
		requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonBayInUse)
		assert.Equal(t, []apperror.FieldViolation{{Field: "bookingIds", Issue: otherBook}, {Field: "bookingIds", Issue: otherBook2}}, asApp(t, err).Details)
	})

	t.Run("refuses to change the type of a bay in use", func(t *testing.T) {
		t.Parallel()

		uc, d := newUseCase(t)
		d.Repo.EXPECT().FindBay(mock.Anything, garageID, liftA, true).Return(bay(), nil)
		d.Repo.EXPECT().FutureBookingIDsOfBay(mock.Anything, garageID, liftA, is(now), domain.MaxBayInUseListed).Return([]string{otherBook}, nil)

		_, err := uc.UpdateBay(t.Context(), req(usecase.BayFields{Type: new(baytype.Wash)}))
		requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonBayInUse)
	})

	t.Run("reactivates without looking at bookings", func(t *testing.T) {
		t.Parallel()

		inactive := bay()
		inactive.IsActive = false

		uc, d := newUseCase(t)
		d.Repo.EXPECT().FindBay(mock.Anything, garageID, liftA, true).Return(inactive, nil)
		d.Repo.EXPECT().SaveBay(mock.Anything, mock.MatchedBy(func(b *domain.Bay) bool { return b.IsActive })).Return(nil)
		d.audited(usecase.ActionBayUpdated)

		got, err := uc.UpdateBay(t.Context(), req(usecase.BayFields{IsActive: new(true)}))
		require.NoError(t, err)
		assert.True(t, got.IsActive)
	})
}

func TestUpdateBayRefusals(t *testing.T) {
	t.Parallel()

	bay := func() *domain.Bay {
		b := garageBays()[0]

		return &b
	}
	req := func(f usecase.BayFields) usecase.UpdateBayRequest {
		return usecase.UpdateBayRequest{GarageID: garageID, BayID: liftA, ActorID: actorID, Fields: f}
	}

	uc, _ := newUseCase(t)

	_, err := uc.UpdateBay(t.Context(), usecase.UpdateBayRequest{GarageID: garageID, BayID: "x"})
	requireApp(t, err, apperror.CodeNotFound, "")

	uc, d := newUseCase(t)
	d.Repo.EXPECT().FindBay(mock.Anything, garageID, liftA, true).Return(nil, domain.ErrBayNotFound)

	_, err = uc.UpdateBay(t.Context(), req(usecase.BayFields{}))
	requireApp(t, err, apperror.CodeNotFound, "")

	uc, d = newUseCase(t)
	d.Repo.EXPECT().FindBay(mock.Anything, garageID, liftA, true).Return(bay(), nil)

	_, err = uc.UpdateBay(t.Context(), req(usecase.BayFields{Name: new("")}))
	requireField(t, err, "bay.name")

	uc, d = newUseCase(t)
	d.Repo.EXPECT().FindBay(mock.Anything, garageID, liftA, true).Return(bay(), nil)
	d.Repo.EXPECT().FutureBookingIDsOfBay(mock.Anything, garageID, liftA, mock.Anything, mock.Anything).Return(nil, errBoom)

	_, err = uc.UpdateBay(t.Context(), req(usecase.BayFields{IsActive: new(false)}))
	requireApp(t, err, apperror.CodeInternal, "")

	uc, d = newUseCase(t)
	d.Repo.EXPECT().FindBay(mock.Anything, garageID, liftA, true).Return(bay(), nil)
	d.Repo.EXPECT().SaveBay(mock.Anything, mock.Anything).Return(domain.ErrBayNameTaken)

	_, err = uc.UpdateBay(t.Context(), req(usecase.BayFields{Name: new("Lift 2")}))
	requireApp(t, err, apperror.CodeAlreadyExists, "")

	uc, d = newUseCaseStrictEvents(t)
	d.Repo.EXPECT().FindBay(mock.Anything, garageID, liftA, true).Return(bay(), nil)
	d.Repo.EXPECT().SaveBay(mock.Anything, mock.Anything).Return(nil)
	d.Audit.EXPECT().Record(mock.Anything, mock.Anything).Return(errBoom)

	_, err = uc.UpdateBay(t.Context(), req(usecase.BayFields{}))
	require.ErrorIs(t, err, errBoom)
}
