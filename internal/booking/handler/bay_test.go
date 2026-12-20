package handler_test

import (
	"context"
	"testing"

	bookingv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/booking/v1"
	commonv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/common/v1"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/internal/booking/handler"
	"github.com/viettechno/vietgara-backend/internal/platform/access"
	"github.com/viettechno/vietgara-backend/internal/platform/feature"
	"github.com/viettechno/vietgara-backend/pkg/baytype"
)

const (
	bayID      = "a0000000-0000-0000-0000-00000000000a"
	otherBayID = "b0000000-0000-0000-0000-00000000000b"
	techID     = "d0000000-0000-0000-0000-00000000000d"
)

func aBay() *domain.Bay {
	return &domain.Bay{ID: bayID, GarageID: garageID, Name: "Lift 1", Type: baytype.Lift, IsActive: true, SortOrder: 1, CreatedAt: now, UpdatedAt: now}
}

func TestBayPolicies(t *testing.T) {
	t.Parallel()

	policies := handler.BayPolicies()
	require.Len(t, policies, 3)

	for method, p := range policies {
		require.NotNil(t, p.Garage, method)
		assert.Equal(t, feature.Booking, p.Feature, method)
		assert.True(t, p.RetryTransaction, method)
	}

	assert.Equal(t, access.Requires(access.BookingRead), *policies[bookingv1.BayService_ListBays_FullMethodName].Garage)
	assert.Equal(t, access.Requires(access.GarageWrite), *policies[bookingv1.BayService_CreateBay_FullMethodName].Garage)
	assert.Equal(t, access.Requires(access.GarageWrite), *policies[bookingv1.BayService_UpdateBay_FullMethodName].Garage)
}

func TestListBaysRPC(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	e.repo.EXPECT().ListBays(mock.Anything, garageID, true).Return([]domain.Bay{*aBay()}, nil)

	got, err := handler.NewBayServer(e.uc).ListBays(signedIn(t), &bookingv1.ListBaysRequest{GarageId: garageID, IncludeInactive: true})
	require.NoError(t, err)
	require.Len(t, got.GetData(), 1)

	bay := got.GetData()[0]
	assert.Equal(t, bayID, bay.GetId())
	assert.Equal(t, commonv1.BayType_BAY_TYPE_LIFT, bay.GetType())
	assert.Equal(t, int32(1), bay.GetSortOrder())
	assert.True(t, bay.GetIsActive())
	assert.True(t, bay.GetCreatedAt().AsTime().Equal(now))

	e = newEnv(t)
	e.repo.EXPECT().ListBays(mock.Anything, garageID, false).Return(nil, errBoom)

	_, err = handler.NewBayServer(e.uc).ListBays(signedIn(t), &bookingv1.ListBaysRequest{GarageId: garageID})
	requireCode(t, err, codes.Internal)
}

func TestCreateBayRPC(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	e.repo.EXPECT().CreateBay(mock.Anything, mock.MatchedBy(func(b *domain.Bay) bool {
		return b.Name == "Lift 1" && b.Type == baytype.Lift && b.SortOrder == 1
	})).RunAndReturn(func(_ context.Context, b *domain.Bay) error { b.CreatedAt, b.UpdatedAt = now, now; return nil })

	got, err := handler.NewBayServer(e.uc).CreateBay(signedIn(t), &bookingv1.CreateBayRequest{
		GarageId: garageID, Bay: &bookingv1.Bay{Name: "Lift 1", Type: commonv1.BayType_BAY_TYPE_LIFT, SortOrder: 1},
	})
	require.NoError(t, err)
	assert.Equal(t, "Lift 1", got.GetName())
	assert.True(t, got.GetIsActive())

	e = newEnv(t)

	_, err = handler.NewBayServer(e.uc).CreateBay(signedIn(t), &bookingv1.CreateBayRequest{
		GarageId: garageID, Bay: &bookingv1.Bay{Name: "Lift 1"},
	})
	requireCode(t, err, codes.InvalidArgument)

	_, err = handler.NewBayServer(e.uc).CreateBay(signedIn(t), &bookingv1.CreateBayRequest{
		GarageId: garageID, Bay: &bookingv1.Bay{Name: "Lift 1", Type: commonv1.BayType(99)},
	})
	requireCode(t, err, codes.InvalidArgument)

	e = newEnv(t)
	e.repo.EXPECT().CreateBay(mock.Anything, mock.Anything).Return(domain.ErrBayNameTaken)

	_, err = handler.NewBayServer(e.uc).CreateBay(signedIn(t), &bookingv1.CreateBayRequest{
		GarageId: garageID, Bay: &bookingv1.Bay{Name: "Lift 1", Type: commonv1.BayType_BAY_TYPE_LIFT},
	})
	requireCode(t, err, codes.AlreadyExists)
}

func TestUpdateBayRPC(t *testing.T) {
	t.Parallel()

	update := func(e *env, req *bookingv1.UpdateBayRequest) (*bookingv1.Bay, error) {
		req.GarageId, req.BayId = garageID, bayID

		return handler.NewBayServer(e.uc).UpdateBay(signedIn(t), req)
	}

	e := newEnv(t)
	e.repo.EXPECT().FindBay(mock.Anything, garageID, bayID, true).Return(aBay(), nil)
	e.repo.EXPECT().FutureBookingIDsOfBay(mock.Anything, garageID, bayID, mock.Anything, domain.MaxBayInUseListed).Return(nil, nil)
	e.repo.EXPECT().SaveBay(mock.Anything, mock.Anything).Return(nil)

	got, err := update(e, &bookingv1.UpdateBayRequest{
		Bay:        &bookingv1.Bay{Name: "Front", SortOrder: 3, Type: commonv1.BayType_BAY_TYPE_WASH},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"name", "sort_order", "type"}},
	})
	require.NoError(t, err)
	assert.Equal(t, "Front", got.GetName())
	assert.Equal(t, int32(3), got.GetSortOrder())
	assert.Equal(t, commonv1.BayType_BAY_TYPE_WASH, got.GetType())
	assert.True(t, got.GetIsActive(), "not in the mask")

	e = newEnv(t)
	e.repo.EXPECT().FindBay(mock.Anything, garageID, bayID, true).Return(aBay(), nil)
	e.repo.EXPECT().SaveBay(mock.Anything, mock.Anything).Return(nil)

	got, err = update(e, &bookingv1.UpdateBayRequest{Bay: &bookingv1.Bay{Name: "Lift 1", Type: commonv1.BayType_BAY_TYPE_LIFT}})
	require.NoError(t, err, "no mask: the name, type and sort order, never is_active")
	assert.True(t, got.GetIsActive())

	e = newEnv(t)
	e.repo.EXPECT().FindBay(mock.Anything, garageID, bayID, true).Return(aBay(), nil)
	e.repo.EXPECT().FutureBookingIDsOfBay(mock.Anything, garageID, bayID, mock.Anything, domain.MaxBayInUseListed).Return([]string{bookingID}, nil)

	_, err = update(e, &bookingv1.UpdateBayRequest{
		Bay: &bookingv1.Bay{IsActive: false}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"is_active"}},
	})
	requireCode(t, err, codes.FailedPrecondition)

	e = newEnv(t)

	_, err = update(e, &bookingv1.UpdateBayRequest{Bay: &bookingv1.Bay{}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"id"}}})
	requireCode(t, err, codes.InvalidArgument)

	_, err = update(e, &bookingv1.UpdateBayRequest{
		Bay: &bookingv1.Bay{Type: commonv1.BayType(99)}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"type"}},
	})
	requireCode(t, err, codes.InvalidArgument)
}

func TestMoveBookingRPC(t *testing.T) {
	t.Parallel()

	arrange := func(t *testing.T, held []domain.Held) *env {
		t.Helper()

		e := newEnv(t)
		e.repo.EXPECT().GetSettings(mock.Anything, garageID).Return(shop(), nil)
		e.repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(stored(domain.StatusConfirmed), nil)
		e.repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
		e.repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(domain.StatusConfirmed), nil)
		e.repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil)
		e.repo.EXPECT().HeldIntervals(mock.Anything, garageID, mock.Anything, mock.Anything, mock.Anything, bookingID).Return(held, nil)

		return e
	}

	// A technician, a bay and a new start, on a garage that has the bay.
	e := arrange(t, nil)
	e.repo.EXPECT().ActiveBays(mock.Anything, garageID, mock.Anything).Unset()
	e.repo.EXPECT().ActiveBays(mock.Anything, garageID, mock.Anything).
		Return([]domain.Bay{{ID: bayID, GarageID: garageID, Name: "Lift 1", Type: baytype.Lift, IsActive: true}}, nil)
	e.jobs.EXPECT().Needs(mock.Anything, garageID, mock.Anything).Return(nil, nil)
	e.staff.EXPECT().Active(mock.Anything, garageID, techID).Return(true, nil)
	e.repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil)

	got, err := e.srv.MoveBooking(signedIn(t), &bookingv1.MoveBookingRequest{
		GarageId: garageID, BookingId: bookingID, StartsAt: timestamppb.New(at(1, 14, 30)), BayId: new(bayID), TechnicianId: new(techID),
	})
	require.NoError(t, err)
	assert.True(t, got.GetStartsAt().AsTime().Equal(at(1, 14, 30)))
	assert.Equal(t, bayID, got.GetBayId())
	assert.Equal(t, techID, got.GetTechnicianId())

	// A technician that is not staff is a validation error on technicianId.
	e = arrange(t, nil)
	e.staff.EXPECT().Active(mock.Anything, garageID, techID).Return(false, nil)

	_, err = e.srv.MoveBooking(signedIn(t), &bookingv1.MoveBookingRequest{
		GarageId: garageID, BookingId: bookingID, StartsAt: timestamppb.New(at(1, 14, 30)), TechnicianId: new(techID),
	})
	requireCode(t, err, codes.InvalidArgument)
}
