package usecase_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/customer/domain"
	"github.com/viettechno/vietgara-backend/internal/customer/usecase"
	"github.com/viettechno/vietgara-backend/internal/mocks"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
	"github.com/viettechno/vietgara-backend/pkg/lifecycle"
)

const (
	garageID   = "garage-1"
	actorID    = "user-1"
	customerID = "11111111-1111-1111-1111-111111111111"
)

var (
	fixedNow = time.Date(2026, 9, 23, 10, 0, 0, 0, time.UTC)
	errBoom  = errors.New("boom")
)

func clock() usecase.Option {
	return usecase.WithClock(func() time.Time { return fixedNow })
}

func assertAppError(t *testing.T, err error, want apperror.Code) {
	t.Helper()

	appErr, ok := apperror.As(err)
	require.True(t, ok, "expected *apperror.AppError, got %v", err)
	assert.Equal(t, want, appErr.Code)
}

// assertReason checks the reason of err when want names one.
func assertReason(t *testing.T, err error, want string) {
	t.Helper()

	if want == "" {
		return
	}

	appErr, ok := apperror.As(err)
	require.True(t, ok)
	assert.Equal(t, want, appErr.ReasonOrDefault())
	require.NotEmpty(t, appErr.Details)
	assert.Equal(t, apperror.FieldViolation{Field: "email", Issue: apperror.IssueTaken}, appErr.Details[0])
}

func existingCustomer() *domain.Customer {
	phone := "0912345678"

	return &domain.Customer{
		ID: customerID, GarageID: garageID, FullName: "Tran Binh", Phone: &phone, VehicleCount: 2,
		ConsentLog: []domain.ConsentRecord{{Granted: true, RecordedAt: fixedNow.Add(-time.Hour)}},
	}
}

func TestCustomerUseCase_Create(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		req       usecase.CreateCustomerRequest
		createErr error
		wantCode  apperror.Code
		// wantReason is the client-facing reason, when the case names one.
		wantReason string
		check      func(t *testing.T, c *domain.Customer)
	}{
		{
			name: "normalizes fields and records consent",
			req: usecase.CreateCustomerRequest{
				GarageID: garageID, ActorID: actorID, FullName: "  Tran Binh ", Phone: new("+84 912 345 678"),
				Email: new(" Binh@Example.com "), Address: new("   "), PersonalDataConsent: true,
			},
			check: func(t *testing.T, c *domain.Customer) {
				t.Helper()
				assert.Equal(t, "Tran Binh", c.FullName)
				assert.Equal(t, "+84912345678", *c.Phone)
				assert.Equal(t, "binh@example.com", *c.Email)
				assert.Nil(t, c.Address, "blank optional fields are stored as NULL")
				assert.Equal(t, actorID, *c.CreatedBy)
				assert.Equal(t, []domain.ConsentRecord{{Granted: true, RecordedAt: fixedNow, RecordedBy: actorID}}, c.ConsentLog)
			},
		},
		{
			name: "records a refused consent without an actor",
			req:  usecase.CreateCustomerRequest{GarageID: garageID, FullName: "Binh"},
			check: func(t *testing.T, c *domain.Customer) {
				t.Helper()
				assert.Nil(t, c.CreatedBy)
				require.Len(t, c.ConsentLog, 1)
				assert.False(t, c.ConsentLog[0].Granted)
			},
		},
		{name: "requires a name", req: usecase.CreateCustomerRequest{FullName: "  "}, wantCode: apperror.CodeInvalidArgument},
		{name: "rejects a bad phone", req: usecase.CreateCustomerRequest{FullName: "A", Phone: new("12")}, wantCode: apperror.CodeInvalidArgument},
		{name: "rejects a bad email", req: usecase.CreateCustomerRequest{FullName: "A", Email: new("x@")}, wantCode: apperror.CodeInvalidArgument},
		{
			name: "rejects a long address", req: usecase.CreateCustomerRequest{FullName: "A", Address: new(strings.Repeat("a", 501))},
			wantCode: apperror.CodeInvalidArgument,
		},
		{name: "maps a taken phone", req: usecase.CreateCustomerRequest{FullName: "A"}, createErr: domain.ErrPhoneTaken, wantCode: apperror.CodeAlreadyExists},
		{name: "maps a taken e-mail", req: usecase.CreateCustomerRequest{FullName: "A"}, createErr: domain.ErrEmailTaken, wantCode: apperror.CodeAlreadyExists, wantReason: domain.ReasonEmailExists},
		{name: "wraps storage failures", req: usecase.CreateCustomerRequest{FullName: "A"}, createErr: errBoom, wantCode: apperror.CodeInternal},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			customers := mocks.NewMockCustomerRepository(t)
			uc := usecase.NewCustomerUseCase(customers, mocks.NewMockVehicleRepository(t), nil, clock())

			if tt.wantCode == "" || tt.createErr != nil {
				customers.EXPECT().Create(mock.Anything, mock.Anything).Return(tt.createErr).Once()
			}

			c, err := uc.Create(t.Context(), tt.req)
			if tt.wantCode != "" {
				assertAppError(t, err, tt.wantCode)
				assertReason(t, err, tt.wantReason)

				return
			}

			require.NoError(t, err)
			assert.NotEmpty(t, c.ID)
			tt.check(t, c)
		})
	}
}

func TestCustomerUseCase_Get(t *testing.T) {
	t.Parallel()

	customers := mocks.NewMockCustomerRepository(t)
	uc := usecase.NewCustomerUseCase(customers, mocks.NewMockVehicleRepository(t), nil)

	customers.EXPECT().FindByID(mock.Anything, garageID, customerID).Return(existingCustomer(), nil).Once()
	customers.EXPECT().FindByID(mock.Anything, garageID, "missing").Return(nil, domain.ErrCustomerNotFound).Once()

	c, err := uc.Get(t.Context(), garageID, customerID)
	require.NoError(t, err)
	assert.Equal(t, "Tran Binh", c.FullName)

	_, err = uc.Get(t.Context(), garageID, "missing")
	assertAppError(t, err, apperror.CodeNotFound)
}

func TestCustomerUseCase_Update(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		req       usecase.UpdateCustomerRequest
		findErr   error
		updateErr error
		wantCode  apperror.Code
		// wantReason is the client-facing reason, when the case names one.
		wantReason string
		check      func(t *testing.T, c *domain.Customer)
	}{
		{
			name: "applies only the given fields and clears blank ones",
			req:  usecase.UpdateCustomerRequest{FullName: new("Tran Van Binh"), Phone: new(""), ActorID: actorID},
			check: func(t *testing.T, c *domain.Customer) {
				t.Helper()
				assert.Equal(t, "Tran Van Binh", c.FullName)
				assert.Nil(t, c.Phone)
				assert.Equal(t, actorID, *c.UpdatedBy)
				assert.Len(t, c.ConsentLog, 1)
			},
		},
		{
			name: "records a withdrawn consent",
			req:  usecase.UpdateCustomerRequest{PersonalDataConsent: new(false), ActorID: actorID},
			check: func(t *testing.T, c *domain.Customer) {
				t.Helper()
				require.Len(t, c.ConsentLog, 2)
				assert.Equal(t, domain.ConsentRecord{Granted: false, RecordedAt: fixedNow, RecordedBy: actorID}, c.ConsentLog[1])
			},
		},
		{
			name: "sets the e-mail language",
			req:  usecase.UpdateCustomerRequest{Locale: new(" EN "), ActorID: actorID},
			check: func(t *testing.T, c *domain.Customer) {
				t.Helper()
				assert.Equal(t, "en", c.Locale)
			},
		},
		{
			name: "records that the customer opted out of e-mails, apart from the personal-data consent",
			req:  usecase.UpdateCustomerRequest{EmailOptOut: new(true), ActorID: actorID},
			check: func(t *testing.T, c *domain.Customer) {
				t.Helper()
				require.NotNil(t, c.EmailOptOutAt)
				require.Len(t, c.ConsentLog, 2)
				assert.Equal(t, domain.ConsentRecord{Purpose: domain.PurposeEmail, Granted: false, RecordedAt: fixedNow, RecordedBy: actorID}, c.ConsentLog[1])
				assert.True(t, c.LatestConsent().Granted, "the personal-data consent is untouched")
			},
		},
		{name: "unknown customer", findErr: domain.ErrCustomerNotFound, wantCode: apperror.CodeNotFound},
		{name: "invalid field", req: usecase.UpdateCustomerRequest{FullName: new("")}, wantCode: apperror.CodeInvalidArgument},
		{name: "invalid locale", req: usecase.UpdateCustomerRequest{Locale: new("fr")}, wantCode: apperror.CodeInvalidArgument},
		{name: "taken phone", req: usecase.UpdateCustomerRequest{Phone: new("0987654321")}, updateErr: domain.ErrPhoneTaken, wantCode: apperror.CodeAlreadyExists},
		{
			name: "taken e-mail", req: usecase.UpdateCustomerRequest{Email: new("an@example.com")}, updateErr: domain.ErrEmailTaken,
			wantCode: apperror.CodeAlreadyExists, wantReason: domain.ReasonEmailExists,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			customers := mocks.NewMockCustomerRepository(t)
			uc := usecase.NewCustomerUseCase(customers, mocks.NewMockVehicleRepository(t), nil, clock())
			tt.req.GarageID, tt.req.CustomerID = garageID, customerID

			if tt.findErr != nil {
				customers.EXPECT().FindByID(mock.Anything, garageID, customerID).Return(nil, tt.findErr).Once()
			} else {
				customers.EXPECT().FindByID(mock.Anything, garageID, customerID).Return(existingCustomer(), nil).Once()
			}

			if tt.check != nil || tt.updateErr != nil {
				customers.EXPECT().Update(mock.Anything, mock.Anything).Return(tt.updateErr).Once()
			}

			c, err := uc.Update(t.Context(), tt.req)
			if tt.wantCode != "" {
				assertAppError(t, err, tt.wantCode)
				assertReason(t, err, tt.wantReason)

				return
			}

			require.NoError(t, err)
			tt.check(t, c)
		})
	}
}

func TestCustomerUseCase_List(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		page       usecase.PageRequest
		wantFilter usecase.ListFilter
		wantPage   int
		wantSize   int
	}{
		{name: "defaults", wantFilter: usecase.ListFilter{Query: "binh", Limit: 20}, wantPage: 1, wantSize: 20},
		{name: "offset from page", page: usecase.PageRequest{Page: 3, PageSize: 10}, wantFilter: usecase.ListFilter{Query: "binh", Limit: 10, Offset: 20}, wantPage: 3, wantSize: 10},
		{name: "caps the page size", page: usecase.PageRequest{Page: -1, PageSize: 500}, wantFilter: usecase.ListFilter{Query: "binh", Limit: 100}, wantPage: 1, wantSize: 100},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			customers := mocks.NewMockCustomerRepository(t)
			uc := usecase.NewCustomerUseCase(customers, mocks.NewMockVehicleRepository(t), nil)
			customers.EXPECT().List(mock.Anything, garageID, tt.wantFilter).Return([]*domain.Customer{existingCustomer()}, 41, nil).Once()

			page, err := uc.List(t.Context(), usecase.ListCustomersRequest{PageRequest: tt.page, GarageID: garageID, Query: " binh "})
			require.NoError(t, err)
			assert.Equal(t, 41, page.Total)
			assert.Equal(t, tt.wantPage, page.Page)
			assert.Equal(t, tt.wantSize, page.PageSize)
			assert.Len(t, page.Items, 1)
		})
	}

	t.Run("wraps storage failures", func(t *testing.T) {
		t.Parallel()
		customers := mocks.NewMockCustomerRepository(t)
		uc := usecase.NewCustomerUseCase(customers, mocks.NewMockVehicleRepository(t), nil)
		customers.EXPECT().List(mock.Anything, garageID, mock.Anything).Return(nil, 0, errBoom).Once()

		_, err := uc.List(t.Context(), usecase.ListCustomersRequest{GarageID: garageID})
		assertAppError(t, err, apperror.CodeInternal)
	})
}

func TestCustomerUseCase_Delete(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		findErr      error
		vehicleIDs   []string
		inUse        bool
		dryRun       bool
		deleteErr    error
		vehicleErr   error
		deactivate   error
		wantOutcome  lifecycle.Outcome
		wantCode     apperror.Code
		wantDelete   bool
		wantDeactive bool
	}{
		{name: "deletes an unused customer and their vehicles", vehicleIDs: []string{vehicleID}, wantOutcome: lifecycle.Deleted, wantDelete: true},
		{name: "deactivates a customer that documents refer to", vehicleIDs: []string{vehicleID}, inUse: true, wantOutcome: lifecycle.Deactivated, wantDeactive: true},
		{name: "a dry run changes nothing", inUse: true, dryRun: true, wantOutcome: lifecycle.Deactivated},
		{name: "unknown customer", findErr: domain.ErrCustomerNotFound, wantCode: apperror.CodeNotFound},
		{name: "delete failure", deleteErr: domain.ErrCustomerNotFound, wantCode: apperror.CodeNotFound, wantDelete: true},
		{name: "vehicle cleanup failure", vehicleErr: errBoom, wantCode: apperror.CodeInternal, wantDelete: true},
		{name: "deactivate failure", inUse: true, deactivate: errBoom, wantCode: apperror.CodeInternal, wantDeactive: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			customers := mocks.NewMockCustomerRepository(t)
			vehicles := mocks.NewMockVehicleRepository(t)
			usage := mocks.NewMockCustomerUsageChecker(t)
			uc := usecase.NewCustomerUseCase(customers, vehicles, usage)

			if tt.findErr != nil {
				customers.EXPECT().FindByID(mock.Anything, garageID, customerID).Return(nil, tt.findErr).Once()
			} else {
				customers.EXPECT().FindByID(mock.Anything, garageID, customerID).Return(existingCustomer(), nil).Once()
				vehicles.EXPECT().IDsByCustomer(mock.Anything, garageID, customerID).Return(tt.vehicleIDs, nil).Once()
				usage.EXPECT().CustomerInUse(mock.Anything, garageID, customerID, tt.vehicleIDs).Return(tt.inUse, nil).Once()
			}

			if tt.wantDelete {
				customers.EXPECT().SoftDelete(mock.Anything, garageID, customerID, actorID).Return(tt.deleteErr).Once()

				if tt.deleteErr == nil {
					vehicles.EXPECT().SoftDeleteByCustomer(mock.Anything, garageID, customerID, actorID).Return(tt.vehicleErr).Once()
				}
			}

			if tt.wantDeactive {
				customers.EXPECT().SetActive(mock.Anything, garageID, customerID, false, actorID).Return(tt.deactivate).Once()
			}

			outcome, err := uc.Delete(t.Context(), usecase.DeleteCustomerRequest{
				GarageID: garageID, CustomerID: customerID, ActorID: actorID, DryRun: tt.dryRun,
			})
			if tt.wantCode != "" {
				assertAppError(t, err, tt.wantCode)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.wantOutcome, outcome)
		})
	}
}

func TestCustomerUseCase_DeleteInUseCheckFailures(t *testing.T) {
	t.Parallel()

	customers := mocks.NewMockCustomerRepository(t)
	vehicles := mocks.NewMockVehicleRepository(t)
	usage := mocks.NewMockCustomerUsageChecker(t)
	uc := usecase.NewCustomerUseCase(customers, vehicles, usage)

	customers.EXPECT().FindByID(mock.Anything, garageID, customerID).Return(existingCustomer(), nil).Twice()
	vehicles.EXPECT().IDsByCustomer(mock.Anything, garageID, customerID).Return(nil, errBoom).Once()
	vehicles.EXPECT().IDsByCustomer(mock.Anything, garageID, customerID).Return([]string{vehicleID}, nil).Once()
	usage.EXPECT().CustomerInUse(mock.Anything, garageID, customerID, []string{vehicleID}).Return(false, errBoom).Once()

	req := usecase.DeleteCustomerRequest{GarageID: garageID, CustomerID: customerID, ActorID: actorID}

	_, err := uc.Delete(t.Context(), req)
	assertAppError(t, err, apperror.CodeInternal)

	_, err = uc.Delete(t.Context(), req)
	assertAppError(t, err, apperror.CodeInternal)
}

func TestCustomerUseCase_OptOutEmail(t *testing.T) {
	t.Parallel()

	t.Run("opts out once", func(t *testing.T) {
		t.Parallel()

		customers := mocks.NewMockCustomerRepository(t)
		uc := usecase.NewCustomerUseCase(customers, mocks.NewMockVehicleRepository(t), nil, clock())

		customers.EXPECT().FindByID(mock.Anything, garageID, customerID).Return(existingCustomer(), nil).Once()
		customers.EXPECT().Update(mock.Anything, mock.MatchedBy(func(c *domain.Customer) bool {
			return c.EmailOptOutAt != nil && len(c.ConsentLog) == 2 && c.ConsentLog[1].RecordedBy == ""
		})).Return(nil).Once()

		require.NoError(t, uc.OptOutEmail(t.Context(), garageID, customerID))
	})

	t.Run("does nothing when already opted out", func(t *testing.T) {
		t.Parallel()

		customers := mocks.NewMockCustomerRepository(t)
		uc := usecase.NewCustomerUseCase(customers, mocks.NewMockVehicleRepository(t), nil, clock())

		customer := existingCustomer()
		customer.SetEmailOptOut(true, fixedNow.Add(-time.Minute), "")
		customers.EXPECT().FindByID(mock.Anything, garageID, customerID).Return(customer, nil).Once()

		require.NoError(t, uc.OptOutEmail(t.Context(), garageID, customerID))
	})

	t.Run("failures", func(t *testing.T) {
		t.Parallel()

		customers := mocks.NewMockCustomerRepository(t)
		uc := usecase.NewCustomerUseCase(customers, mocks.NewMockVehicleRepository(t), nil, clock())

		customers.EXPECT().FindByID(mock.Anything, garageID, "missing").Return(nil, domain.ErrCustomerNotFound).Once()
		customers.EXPECT().FindByID(mock.Anything, garageID, customerID).Return(existingCustomer(), nil).Once()
		customers.EXPECT().Update(mock.Anything, mock.Anything).Return(errBoom).Once()

		assertAppError(t, uc.OptOutEmail(t.Context(), garageID, "missing"), apperror.CodeNotFound)
		assertAppError(t, uc.OptOutEmail(t.Context(), garageID, customerID), apperror.CodeInternal)
	})
}

func TestCustomerUseCase_Activate(t *testing.T) {
	t.Parallel()

	customers := mocks.NewMockCustomerRepository(t)
	uc := usecase.NewCustomerUseCase(customers, mocks.NewMockVehicleRepository(t), nil)

	customers.EXPECT().SetActive(mock.Anything, garageID, customerID, true, actorID).Return(nil).Once()
	customers.EXPECT().FindByID(mock.Anything, garageID, customerID).Return(existingCustomer(), nil).Once()
	customers.EXPECT().SetActive(mock.Anything, garageID, "missing", true, actorID).Return(domain.ErrCustomerNotFound).Once()

	c, err := uc.Activate(t.Context(), garageID, customerID, actorID)
	require.NoError(t, err)
	assert.Equal(t, customerID, c.ID)

	_, err = uc.Activate(t.Context(), garageID, "missing", actorID)
	assertAppError(t, err, apperror.CodeNotFound)
}

func TestCustomerUseCase_Lookup(t *testing.T) {
	t.Parallel()

	phone, email := "+84911000001", "an@vietgara.test"
	an := &domain.Customer{ID: "c-an", GarageID: garageID, FullName: "An", Phone: &phone, Email: &email}
	other := &domain.Customer{ID: "c-other", GarageID: garageID, FullName: "Other", Phone: new("+84911000011")}

	newUC := func(t *testing.T, users usecase.UserDirectory) (*usecase.CustomerUseCase, *mocks.MockCustomerRepository) {
		t.Helper()

		customers := mocks.NewMockCustomerRepository(t)

		return usecase.NewCustomerUseCase(customers, mocks.NewMockVehicleRepository(t), nil, usecase.WithUserDirectory(users)), customers
	}

	t.Run("a phone in any form finds only the exact number", func(t *testing.T) {
		t.Parallel()

		for _, written := range []string{"0911000001", "+84911000001", "0911 000 001", "84911000001"} {
			uc, customers := newUC(t, directory{})
			// The search is a substring match: the neighbour comes back too and is dropped.
			customers.EXPECT().List(mock.Anything, garageID, usecase.ListFilter{Query: "+84911000001", Limit: 20}).
				Return([]*domain.Customer{an, other}, 2, nil).Once()

			found, err := uc.Lookup(t.Context(), garageID, written, "")
			require.NoError(t, err, written)
			require.Len(t, found.Customers, 1, written)
			assert.Equal(t, "c-an", found.Customers[0].ID)
			assert.False(t, found.UserExists, "no e-mail asked, so no user is looked for")
		}
	})

	t.Run("an e-mail matches whatever its case and says whether a user owns it", func(t *testing.T) {
		t.Parallel()

		uc, customers := newUC(t, directory{byEmail: map[string]string{"an@vietgara.test": "user-1"}})
		customers.EXPECT().List(mock.Anything, garageID, usecase.ListFilter{Query: "an@vietgara.test", Limit: 20}).
			Return([]*domain.Customer{an}, 1, nil).Once()

		found, err := uc.Lookup(t.Context(), garageID, "", " An@Vietgara.TEST ")
		require.NoError(t, err)
		require.Len(t, found.Customers, 1)
		assert.True(t, found.UserExists)
	})

	t.Run("a profile found by both is listed once", func(t *testing.T) {
		t.Parallel()

		uc, customers := newUC(t, directory{})
		customers.EXPECT().List(mock.Anything, garageID, mock.Anything).Return([]*domain.Customer{an}, 1, nil).Twice()

		found, err := uc.Lookup(t.Context(), garageID, "0911000001", "an@vietgara.test")
		require.NoError(t, err)
		assert.Len(t, found.Customers, 1)
		assert.False(t, found.UserExists)
	})

	t.Run("an e-mail nobody uses finds nothing and no user", func(t *testing.T) {
		t.Parallel()

		uc, customers := newUC(t, directory{})
		customers.EXPECT().List(mock.Anything, garageID, mock.Anything).Return(nil, 0, nil).Once()

		found, err := uc.Lookup(t.Context(), garageID, "", "nobody@vietgara.test")
		require.NoError(t, err)
		assert.Empty(t, found.Customers)
		assert.False(t, found.UserExists)
	})

	t.Run("without a directory no user is reported", func(t *testing.T) {
		t.Parallel()

		customers := mocks.NewMockCustomerRepository(t)
		uc := usecase.NewCustomerUseCase(customers, mocks.NewMockVehicleRepository(t), nil)
		customers.EXPECT().List(mock.Anything, garageID, mock.Anything).Return(nil, 0, nil).Once()

		found, err := uc.Lookup(t.Context(), garageID, "", "an@vietgara.test")
		require.NoError(t, err)
		assert.False(t, found.UserExists)
	})

	t.Run("a contact is required and must be valid", func(t *testing.T) {
		t.Parallel()

		uc, _ := newUC(t, directory{})

		for _, contact := range [][2]string{{"", ""}, {"  ", " "}, {"abc", ""}, {"", "not-an-email"}} {
			_, err := uc.Lookup(t.Context(), garageID, contact[0], contact[1])
			assertAppError(t, err, apperror.CodeInvalidArgument)
		}
	})

	t.Run("storage failures are internal errors", func(t *testing.T) {
		t.Parallel()

		uc, customers := newUC(t, directory{})
		customers.EXPECT().List(mock.Anything, garageID, mock.Anything).Return(nil, 0, errBoom).Once()

		_, err := uc.Lookup(t.Context(), garageID, "0911000001", "")
		assertAppError(t, err, apperror.CodeInternal)
	})
}
