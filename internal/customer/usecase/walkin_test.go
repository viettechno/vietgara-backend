package usecase_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/customer/domain"
	"github.com/viettechno/vietgara-backend/internal/customer/usecase"
	"github.com/viettechno/vietgara-backend/internal/mocks"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

func visitor() usecase.WalkInRequest {
	return usecase.WalkInRequest{GarageID: garageID, FullName: " QA Visitor ", Email: "Visitor@Example.TEST", Phone: "0933000013", Locale: "en"}
}

func walkInUseCase(t *testing.T) (*usecase.CustomerUseCase, *mocks.MockCustomerRepository) {
	t.Helper()

	customers := mocks.NewMockCustomerRepository(t)

	return usecase.NewCustomerUseCase(customers, mocks.NewMockVehicleRepository(t), nil), customers
}

//nolint:funlen // one table of cases, read top to bottom
func TestResolveWalkIn(t *testing.T) {
	t.Parallel()

	t.Run("a verified e-mail finds the customer and writes nothing over it", func(t *testing.T) {
		t.Parallel()

		uc, customers := walkInUseCase(t)
		existing := existingCustomer()
		customers.EXPECT().FindByEmail(mock.Anything, garageID, "visitor@example.test").Return(existing, nil)

		got, err := uc.ResolveWalkIn(t.Context(), visitor())
		require.NoError(t, err)
		assert.Same(t, existing, got.Customer)
		assert.False(t, got.Created)
		assert.Empty(t, got.PhoneOwnerID)
		assert.Equal(t, "0912345678", *got.Customer.Phone, "the typed phone is not written over")
	})

	t.Run("a deactivated customer is found as it is", func(t *testing.T) {
		t.Parallel()

		uc, customers := walkInUseCase(t)
		existing := existingCustomer()
		existing.IsActive = false
		customers.EXPECT().FindByEmail(mock.Anything, garageID, "visitor@example.test").Return(existing, nil)

		got, err := uc.ResolveWalkIn(t.Context(), visitor())
		require.NoError(t, err)
		assert.False(t, got.Customer.IsActive, "not reactivated")
	})

	t.Run("no customer with the e-mail and a free phone: a walk-in customer with both", func(t *testing.T) {
		t.Parallel()

		uc, customers := walkInUseCase(t)
		customers.EXPECT().FindByEmail(mock.Anything, garageID, "visitor@example.test").Return(nil, domain.ErrCustomerNotFound)

		var inserted *domain.Customer

		customers.EXPECT().InsertIfEmailFree(mock.Anything, mock.Anything).RunAndReturn(func(_ context.Context, c *domain.Customer) (bool, error) {
			inserted = c

			return true, nil
		})

		got, err := uc.ResolveWalkIn(t.Context(), visitor())
		require.NoError(t, err)
		assert.True(t, got.Created)
		assert.Empty(t, got.PhoneOwnerID)
		require.NotNil(t, inserted)
		assert.Equal(t, "QA Visitor", inserted.FullName)
		assert.Equal(t, "visitor@example.test", *inserted.Email)
		assert.Equal(t, "+84933000013", *inserted.Phone)
		assert.Equal(t, "en", inserted.Locale)
		assert.Nil(t, inserted.CreatedBy, "a visitor is no staff member")
		assert.True(t, inserted.IsActive, "a new customer is active")
	})

	t.Run("a phone another customer has is left off and flagged", func(t *testing.T) {
		t.Parallel()

		uc, customers := walkInUseCase(t)
		customers.EXPECT().FindByEmail(mock.Anything, garageID, "visitor@example.test").Return(nil, domain.ErrCustomerNotFound).Once()

		calls := 0

		customers.EXPECT().InsertIfEmailFree(mock.Anything, mock.Anything).RunAndReturn(func(_ context.Context, c *domain.Customer) (bool, error) {
			calls++

			if calls == 1 {
				require.NotNil(t, c.Phone)

				return false, domain.ErrPhoneTaken
			}

			assert.Nil(t, c.Phone, "retried without the phone")

			return true, nil
		})
		customers.EXPECT().FindByPhone(mock.Anything, garageID, "+84933000013").Return(&domain.Customer{ID: newCustomerID}, nil)

		got, err := uc.ResolveWalkIn(t.Context(), visitor())
		require.NoError(t, err)
		assert.True(t, got.Created)
		assert.Equal(t, newCustomerID, got.PhoneOwnerID)
		assert.Nil(t, got.Customer.Phone)
		assert.Equal(t, 2, calls)
	})

	t.Run("two verifications at once end on one customer", func(t *testing.T) {
		t.Parallel()

		uc, customers := walkInUseCase(t)
		winner := existingCustomer()

		customers.EXPECT().FindByEmail(mock.Anything, garageID, "visitor@example.test").Return(nil, domain.ErrCustomerNotFound).Once()
		customers.EXPECT().InsertIfEmailFree(mock.Anything, mock.Anything).Return(false, nil)
		customers.EXPECT().FindByEmail(mock.Anything, garageID, "visitor@example.test").Return(winner, nil).Once()

		got, err := uc.ResolveWalkIn(t.Context(), visitor())
		require.NoError(t, err)
		assert.Same(t, winner, got.Customer)
		assert.False(t, got.Created)
	})

	t.Run("a phone owner that cannot be found is no flag", func(t *testing.T) {
		t.Parallel()

		uc, customers := walkInUseCase(t)
		customers.EXPECT().FindByEmail(mock.Anything, garageID, mock.Anything).Return(nil, domain.ErrCustomerNotFound)
		customers.EXPECT().InsertIfEmailFree(mock.Anything, mock.Anything).Return(false, domain.ErrPhoneTaken).Once()
		customers.EXPECT().InsertIfEmailFree(mock.Anything, mock.Anything).Return(true, nil).Once()
		customers.EXPECT().FindByPhone(mock.Anything, garageID, mock.Anything).Return(nil, domain.ErrCustomerNotFound)

		got, err := uc.ResolveWalkIn(t.Context(), visitor())
		require.NoError(t, err)
		assert.Empty(t, got.PhoneOwnerID)
	})

	t.Run("refusals and failures", func(t *testing.T) {
		t.Parallel()

		uc, _ := walkInUseCase(t)
		req := visitor()
		req.Email = "nope"

		_, err := uc.ResolveWalkIn(t.Context(), req)
		require.Error(t, err)

		uc, customers := walkInUseCase(t)
		customers.EXPECT().FindByEmail(mock.Anything, garageID, mock.Anything).Return(nil, errBoom)

		_, err = uc.ResolveWalkIn(t.Context(), visitor())
		requireCode(t, err, apperror.CodeInternal)

		uc, customers = walkInUseCase(t)
		customers.EXPECT().FindByEmail(mock.Anything, garageID, mock.Anything).Return(nil, domain.ErrCustomerNotFound)

		req = visitor()
		req.FullName = "  "

		_, err = uc.ResolveWalkIn(t.Context(), req)
		require.Error(t, err)

		uc, customers = walkInUseCase(t)
		customers.EXPECT().FindByEmail(mock.Anything, garageID, mock.Anything).Return(nil, domain.ErrCustomerNotFound)
		customers.EXPECT().InsertIfEmailFree(mock.Anything, mock.Anything).Return(false, errBoom)

		_, err = uc.ResolveWalkIn(t.Context(), visitor())
		requireCode(t, err, apperror.CodeInternal)

		uc, customers = walkInUseCase(t)
		customers.EXPECT().FindByEmail(mock.Anything, garageID, mock.Anything).Return(nil, domain.ErrCustomerNotFound).Once()
		customers.EXPECT().InsertIfEmailFree(mock.Anything, mock.Anything).Return(false, nil)
		customers.EXPECT().FindByEmail(mock.Anything, garageID, mock.Anything).Return(nil, errBoom).Once()

		_, err = uc.ResolveWalkIn(t.Context(), visitor())
		requireCode(t, err, apperror.CodeInternal)
	})
}

func requireCode(t *testing.T, err error, code apperror.Code) {
	t.Helper()

	var appErr *apperror.AppError

	require.ErrorAs(t, err, &appErr)
	assert.Equal(t, code, appErr.Code)
}

//nolint:funlen // one table of cases, read top to bottom
func TestResolveByPlate(t *testing.T) {
	t.Parallel()

	t.Run("the customer's own active vehicle is found", func(t *testing.T) {
		t.Parallel()

		uc, vehicles, _ := newVehicleUseCase(t)
		v := existingVehicle()
		vehicles.EXPECT().FindByPlateKey(mock.Anything, garageID, "51F12345").Return(v, nil)

		got, err := uc.ResolveByPlate(t.Context(), garageID, customerID, " 51f-123.45 ")
		require.NoError(t, err)
		assert.Same(t, v, got)
	})

	t.Run("the customer's own deactivated vehicle is not linked", func(t *testing.T) {
		t.Parallel()

		uc, vehicles, _ := newVehicleUseCase(t)
		v := existingVehicle()
		v.IsActive = false
		vehicles.EXPECT().FindByPlateKey(mock.Anything, garageID, "51F12345").Return(v, nil)

		got, err := uc.ResolveByPlate(t.Context(), garageID, customerID, "51F-123.45")
		require.NoError(t, err)
		assert.Nil(t, got, "the booking keeps the plate and no vehicle")
	})

	t.Run("another customer's vehicle is nobody's here", func(t *testing.T) {
		t.Parallel()

		uc, vehicles, _ := newVehicleUseCase(t)
		vehicles.EXPECT().FindByPlateKey(mock.Anything, garageID, "51F12345").Return(existingVehicle(), nil)

		got, err := uc.ResolveByPlate(t.Context(), garageID, newCustomerID, "51F-123.45")
		require.NoError(t, err)
		assert.Nil(t, got)
	})

	t.Run("a new plate makes a vehicle", func(t *testing.T) {
		t.Parallel()

		uc, vehicles, _ := newVehicleUseCase(t)
		vehicles.EXPECT().FindByPlateKey(mock.Anything, garageID, "29B13013").Return(nil, domain.ErrVehicleNotFound)
		vehicles.EXPECT().InsertIfPlateFree(mock.Anything, mock.MatchedBy(func(v *domain.Vehicle) bool {
			return v.LicensePlate == "29B-130.13" && v.CustomerID == customerID && v.GarageID == garageID
		})).Return(true, nil)

		got, err := uc.ResolveByPlate(t.Context(), garageID, customerID, "29b-130.13")
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, "29B-130.13", got.LicensePlate)
	})

	t.Run("a plate taken in the same instant ends on whoever has it", func(t *testing.T) {
		t.Parallel()

		uc, vehicles, _ := newVehicleUseCase(t)
		vehicles.EXPECT().FindByPlateKey(mock.Anything, garageID, "29B13013").Return(nil, domain.ErrVehicleNotFound).Once()
		vehicles.EXPECT().InsertIfPlateFree(mock.Anything, mock.Anything).Return(false, nil)

		mine := existingVehicle()
		vehicles.EXPECT().FindByPlateKey(mock.Anything, garageID, "29B13013").Return(mine, nil).Once()

		got, err := uc.ResolveByPlate(t.Context(), garageID, customerID, "29B-130.13")
		require.NoError(t, err)
		assert.Same(t, mine, got)

		uc, vehicles, _ = newVehicleUseCase(t)
		vehicles.EXPECT().FindByPlateKey(mock.Anything, garageID, "29B13013").Return(nil, domain.ErrVehicleNotFound).Once()
		vehicles.EXPECT().InsertIfPlateFree(mock.Anything, mock.Anything).Return(false, nil)

		inactive := existingVehicle()
		inactive.IsActive = false
		vehicles.EXPECT().FindByPlateKey(mock.Anything, garageID, "29B13013").Return(inactive, nil).Once()

		got, err = uc.ResolveByPlate(t.Context(), garageID, customerID, "29B-130.13")
		require.NoError(t, err)
		assert.Nil(t, got, "taken in the same instant and deactivated since")

		uc, vehicles, _ = newVehicleUseCase(t)
		vehicles.EXPECT().FindByPlateKey(mock.Anything, garageID, "29B13013").Return(nil, domain.ErrVehicleNotFound).Once()
		vehicles.EXPECT().InsertIfPlateFree(mock.Anything, mock.Anything).Return(false, nil)
		vehicles.EXPECT().FindByPlateKey(mock.Anything, garageID, "29B13013").Return(existingVehicle(), nil).Once()

		got, err = uc.ResolveByPlate(t.Context(), garageID, newCustomerID, "29B-130.13")
		require.NoError(t, err)
		assert.Nil(t, got)

		uc, vehicles, _ = newVehicleUseCase(t)
		vehicles.EXPECT().FindByPlateKey(mock.Anything, garageID, "29B13013").Return(nil, domain.ErrVehicleNotFound).Once()
		vehicles.EXPECT().InsertIfPlateFree(mock.Anything, mock.Anything).Return(false, nil)
		vehicles.EXPECT().FindByPlateKey(mock.Anything, garageID, "29B13013").Return(nil, domain.ErrVehicleNotFound).Once()

		got, err = uc.ResolveByPlate(t.Context(), garageID, customerID, "29B-130.13")
		require.NoError(t, err)
		assert.Nil(t, got, "taken and gone again")
	})

	t.Run("refusals and failures", func(t *testing.T) {
		t.Parallel()

		uc, _, _ := newVehicleUseCase(t)

		_, err := uc.ResolveByPlate(t.Context(), garageID, customerID, "x")
		require.Error(t, err)

		uc, vehicles, _ := newVehicleUseCase(t)
		vehicles.EXPECT().FindByPlateKey(mock.Anything, garageID, mock.Anything).Return(nil, errBoom)

		_, err = uc.ResolveByPlate(t.Context(), garageID, customerID, "29B-130.13")
		requireCode(t, err, apperror.CodeInternal)

		uc, vehicles, _ = newVehicleUseCase(t)
		vehicles.EXPECT().FindByPlateKey(mock.Anything, garageID, mock.Anything).Return(nil, domain.ErrVehicleNotFound)
		vehicles.EXPECT().InsertIfPlateFree(mock.Anything, mock.Anything).Return(false, errBoom)

		_, err = uc.ResolveByPlate(t.Context(), garageID, customerID, "29B-130.13")
		requireCode(t, err, apperror.CodeInternal)

		uc, vehicles, _ = newVehicleUseCase(t)
		vehicles.EXPECT().FindByPlateKey(mock.Anything, garageID, mock.Anything).Return(nil, domain.ErrVehicleNotFound).Once()
		vehicles.EXPECT().InsertIfPlateFree(mock.Anything, mock.Anything).Return(false, nil)
		vehicles.EXPECT().FindByPlateKey(mock.Anything, garageID, mock.Anything).Return(nil, errBoom).Once()

		_, err = uc.ResolveByPlate(t.Context(), garageID, customerID, "29B-130.13")
		requireCode(t, err, apperror.CodeInternal)
	})
}
