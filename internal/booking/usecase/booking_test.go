package usecase_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/internal/booking/usecase"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

// stored is a confirmed booking of the shop at 10:00 tomorrow.
func stored(status domain.Status) *domain.Booking {
	b := domain.NewStaffBooking(bookingID, garageID, at(1, 10, 0), at(1, 11, 0), now.Add(-time.Hour))
	b.Status = status
	b.CustomerID, b.VehicleID = new(customerID), new(vehicleID)
	b.ContactName, b.VehiclePlate, b.JobIDs = "An Nguyen", "51A-111.11", []string{jobID}

	return b
}

func an() usecase.CustomerView {
	return usecase.CustomerView{ID: customerID, Name: "An Nguyen", Email: new("an@example.test"), Phone: new("+84911000001"), Locale: "vi", Active: true}
}

func vios() usecase.VehicleView {
	return usecase.VehicleView{ID: vehicleID, CustomerID: customerID, Plate: "51A-111.11", Active: true}
}

func createRequest() usecase.CreateRequest {
	return usecase.CreateRequest{
		GarageID: garageID, ActorID: actorID, CustomerID: customerID, VehicleID: vehicleID, JobIDs: []string{jobID},
		StartsAt: at(1, 10, 0), Description: "  Brake noise ",
	}
}

// beforeLock expects the reads before the lock of a create: the jobs, the zone
// and the settings.
func (d *deps) beforeLock() {
	d.Jobs.EXPECT().CheckActive(mock.Anything, garageID, []string{jobID}).Return(nil)
	d.timezone(zoneName)
	d.settings(shop())
}

// lockedDay expects the lock of the local day offset days from today.
func (d *deps) lockedDay(offset int) {
	d.Repo.EXPECT().LockDay(mock.Anything, garageID, is(at(offset, 0, 0))).Return(nil).Once()
}

// slotWithTaken expects the check of the 10:00 slot tomorrow, with n places taken.
func (d *deps) slotWithTaken(n int) {
	d.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, is(at(1, 0, 0)), is(at(2, 0, 0))).Return(nil, nil).Once()
	d.Repo.EXPECT().HeldIntervals(mock.Anything, garageID, is(at(1, 10, 0)), is(at(1, 11, 0)), is(now), "").Return(held(n), nil).Once()
}

func TestCreateWithACustomerAndVehicle(t *testing.T) {
	t.Parallel()

	uc, d := newUseCase(t)
	d.beforeLock()
	d.lockedDay(1)
	d.slotWithTaken(1)
	d.Customers.EXPECT().Vehicle(mock.Anything, garageID, vehicleID).Return(vios(), nil)
	d.Customers.EXPECT().Customer(mock.Anything, garageID, customerID).Return(an(), nil)
	d.Repo.EXPECT().CreateBooking(mock.Anything, mock.MatchedBy(func(b *domain.Booking) bool {
		return b.Status == domain.StatusConfirmed && b.Source == domain.SourceStaff && b.GarageID == garageID &&
			b.StartsAt.Equal(at(1, 10, 0)) && b.EndsAt.Equal(at(1, 11, 0)) && *b.CustomerID == customerID && *b.VehicleID == vehicleID &&
			b.ContactName == "An Nguyen" && *b.ContactEmail == "an@example.test" && *b.ContactPhone == "+84911000001" &&
			b.VehiclePlate == "51A-111.11" && b.Description == "Brake noise" && b.Locale == "vi" && b.ConfirmedAt != nil
	})).Return(nil)
	d.audited(usecase.ActionCreated)

	got, err := uc.Create(t.Context(), createRequest())
	require.NoError(t, err)
	assert.False(t, got.OutsideWorkingHours)
	assert.Equal(t, domain.StatusConfirmed, got.Status)
}

func TestCreateWithATypedContactMakesAWalkInCustomer(t *testing.T) {
	t.Parallel()

	req := createRequest()
	req.CustomerID, req.VehicleID = "", ""
	req.Contact = usecase.Contact{Name: "  Binh Tran ", Email: "Binh@Example.TEST", Phone: "0911 000 002"}
	req.VehiclePlate = "51B-222.22"

	uc, d := newUseCase(t)
	d.beforeLock()
	d.lockedDay(1)
	d.slotWithTaken(0)
	d.Customers.EXPECT().CreateWalkIn(mock.Anything, garageID, actorID,
		usecase.Contact{Name: "Binh Tran", Email: "binh@example.test", Phone: "+84911000002"}).
		Return(usecase.CustomerView{ID: customerID, Name: "Binh Tran", Email: new("binh@example.test"), Phone: new("+84911000002"), Locale: "en", Active: true}, nil)
	d.Customers.EXPECT().VehicleByPlate(mock.Anything, garageID, actorID, customerID, "51B-222.22").
		Return(usecase.VehicleView{ID: vehicleID, CustomerID: customerID, Plate: "51B-222.22", Active: true}, nil)
	d.Repo.EXPECT().CreateBooking(mock.Anything, mock.MatchedBy(func(b *domain.Booking) bool {
		return b.ContactName == "Binh Tran" && b.VehiclePlate == "51B-222.22" && b.Locale == "en"
	})).Return(nil)
	d.audited(usecase.ActionCreated)

	_, err := uc.Create(t.Context(), req)
	require.NoError(t, err)
}

func TestCreateWithACustomerAndAPlate(t *testing.T) {
	t.Parallel()

	req := createRequest()
	req.VehicleID, req.VehiclePlate = "", "51A-111.11"

	uc, d := newUseCase(t)
	d.beforeLock()
	d.lockedDay(1)
	d.slotWithTaken(0)
	d.Customers.EXPECT().Customer(mock.Anything, garageID, customerID).Return(an(), nil)
	d.Customers.EXPECT().VehicleByPlate(mock.Anything, garageID, actorID, customerID, "51A-111.11").Return(vios(), nil)
	d.Repo.EXPECT().CreateBooking(mock.Anything, mock.Anything).Return(nil)
	d.audited(usecase.ActionCreated)

	_, err := uc.Create(t.Context(), req)
	require.NoError(t, err)
}

func TestCreateWithAVehicleNamesItsCustomer(t *testing.T) {
	t.Parallel()

	req := createRequest()
	req.CustomerID = ""

	uc, d := newUseCase(t)
	d.beforeLock()
	d.lockedDay(1)
	d.slotWithTaken(0)
	d.Customers.EXPECT().Vehicle(mock.Anything, garageID, vehicleID).Return(vios(), nil)
	d.Customers.EXPECT().Customer(mock.Anything, garageID, customerID).Return(an(), nil)
	d.Repo.EXPECT().CreateBooking(mock.Anything, mock.Anything).Return(nil)
	d.audited(usecase.ActionCreated)

	_, err := uc.Create(t.Context(), req)
	require.NoError(t, err)
}

func TestCreateFullSlotListsTheNextFreeStarts(t *testing.T) {
	t.Parallel()

	uc, d := newUseCase(t)
	d.beforeLock()
	d.lockedDay(1)
	d.slotWithTaken(2)
	// The refusal looks for the next free starts from that day on.
	d.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, is(at(1, 0, 0)), is(at(15, 0, 0))).Return(nil, nil)
	d.Repo.EXPECT().HeldIntervals(mock.Anything, garageID, mock.Anything, mock.Anything, is(now), "").Return([]domain.Held{
		{StartsAt: at(1, 10, 0), EndsAt: at(1, 11, 0)}, {StartsAt: at(1, 10, 0), EndsAt: at(1, 11, 0)}, // the full slot
		{StartsAt: at(1, 11, 0), EndsAt: at(1, 12, 0)}, {StartsAt: at(1, 11, 0), EndsAt: at(1, 12, 0)}, // the next one is full too
	}, nil)

	_, err := uc.Create(t.Context(), createRequest())
	requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonSlotFull)
	appErr := asApp(t, err)
	require.Len(t, appErr.Details, 5, "at most five starts are listed")

	for _, detail := range appErr.Details {
		assert.Equal(t, "nextFreeStarts", detail.Field)
	}

	assert.Equal(t, "2026-12-03T06:30:00Z", appErr.Details[0].Issue, "13:30 tomorrow, local time, in UTC: the 11:00 slot is full")
	assert.Equal(t, "2026-12-03T07:30:00Z", appErr.Details[1].Issue)
}

func TestCreateOverbookedIsAllowedWithTheFlag(t *testing.T) {
	t.Parallel()

	req := createRequest()
	req.Overbook = true

	uc, d := newUseCase(t)
	d.beforeLock()
	d.lockedDay(1)
	d.slotWithTaken(2)
	d.Customers.EXPECT().Vehicle(mock.Anything, garageID, vehicleID).Return(vios(), nil)
	d.Customers.EXPECT().Customer(mock.Anything, garageID, customerID).Return(an(), nil)
	d.Repo.EXPECT().CreateBooking(mock.Anything, mock.Anything).Return(nil)
	d.audited(usecase.ActionCreated)

	_, err := uc.Create(t.Context(), req)
	require.NoError(t, err)
}

func TestCreateFullSlotListFailure(t *testing.T) {
	t.Parallel()

	uc, d := newUseCase(t)
	d.beforeLock()
	d.lockedDay(1)
	d.slotWithTaken(2)
	d.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, is(at(1, 0, 0)), is(at(15, 0, 0))).Return(nil, errBoom)

	_, err := uc.Create(t.Context(), createRequest())
	requireApp(t, err, apperror.CodeInternal, "")
}

func TestCreateRefusesAStartThatIsNotASlot(t *testing.T) {
	t.Parallel()

	for name, start := range map[string]time.Time{
		"off the grid":     at(1, 10, 30),
		"in the lunch gap": at(1, 12, 30),
		"on a closed day":  at(4, 10, 0),
		"in the past":      at(0, 9, 0),
	} {
		uc, d := newUseCase(t)
		d.beforeLock()
		d.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
		d.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil)

		req := createRequest()
		req.StartsAt = start

		_, err := uc.Create(t.Context(), req)
		requireField(t, err, "startsAt")
		assert.NotEmpty(t, name)
	}

	uc, d := newUseCase(t)
	d.beforeLock()
	d.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
	d.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, is(at(1, 0, 0)), is(at(2, 0, 0))).
		Return([]domain.BlockedPeriod{{StartsAt: at(1, 0, 0), EndsAt: at(2, 0, 0)}}, nil)

	_, err := uc.Create(t.Context(), createRequest())
	requireField(t, err, "startsAt")
}

func TestCreateRefusesBadInput(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		mutate func(*usecase.CreateRequest)
		field  string
	}{
		"no job":              {func(r *usecase.CreateRequest) { r.JobIDs = nil }, "jobIds"},
		"eleven jobs":         {func(r *usecase.CreateRequest) { r.JobIDs = strings.Split(strings.Repeat("x,", 10)+"y", ",") }, "jobIds"},
		"a job that is no id": {func(r *usecase.CreateRequest) { r.JobIDs = []string{"fix brakes"} }, "jobIds"},
		"a long description":  {func(r *usecase.CreateRequest) { r.Description = strings.Repeat("x", 1001) }, "description"},
		"no start":            {func(r *usecase.CreateRequest) { r.StartsAt = time.Time{} }, "startsAt"},
		"nobody":              {func(r *usecase.CreateRequest) { r.CustomerID, r.VehicleID = "", "" }, "contact.name"},
		"a long name": {func(r *usecase.CreateRequest) {
			r.CustomerID, r.VehicleID, r.Contact.Name = "", "", strings.Repeat("x", 101)
		}, "contact.name"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			uc, _ := newUseCase(t)
			req := createRequest()
			tc.mutate(&req)

			_, err := uc.Create(t.Context(), req)
			requireField(t, err, tc.field)
		})
	}
}

func TestCreateRefusesBadContactAndPlate(t *testing.T) {
	t.Parallel()

	typed := func() usecase.CreateRequest {
		r := createRequest()
		r.CustomerID, r.VehicleID = "", ""
		r.Contact = usecase.Contact{Name: "Binh"}
		r.VehiclePlate = "51B-222.22"

		return r
	}

	arrange := func(t *testing.T) (*usecase.UseCase, *deps) {
		t.Helper()

		uc, d := newUseCase(t)
		d.beforeLock()
		d.lockedDay(1)
		d.slotWithTaken(0)

		return uc, d
	}

	uc, _ := arrange(t)
	req := typed()
	req.Contact.Email = "not an address"
	_, err := uc.Create(t.Context(), req)
	requireField(t, err, "contact.email")

	uc, _ = arrange(t)
	req = typed()
	req.Contact.Phone = "abc"
	_, err = uc.Create(t.Context(), req)
	requireField(t, err, "contact.phone")

	uc, d := arrange(t)
	req = typed()

	d.Customers.EXPECT().CreateWalkIn(mock.Anything, garageID, actorID, mock.Anything).
		Return(usecase.CustomerView{}, apperror.New(apperror.CodeAlreadyExists, "e-mail").WithReason("CUSTOMER_EMAIL_EXISTS"))

	_, err = uc.Create(t.Context(), req)
	requireApp(t, err, apperror.CodeAlreadyExists, "CUSTOMER_EMAIL_EXISTS")

	uc, d = arrange(t)
	d.Customers.EXPECT().CreateWalkIn(mock.Anything, garageID, actorID, mock.Anything).Return(usecase.CustomerView{}, errBoom)

	_, err = uc.Create(t.Context(), typed())
	requireApp(t, err, apperror.CodeInternal, "")

	uc, d = arrange(t)
	req = typed()
	req.VehiclePlate = "  "

	d.Customers.EXPECT().CreateWalkIn(mock.Anything, garageID, actorID, mock.Anything).Return(an(), nil)

	_, err = uc.Create(t.Context(), req)
	requireField(t, err, "vehiclePlate")

	uc, d = arrange(t)
	d.Customers.EXPECT().CreateWalkIn(mock.Anything, garageID, actorID, mock.Anything).Return(an(), nil)
	d.Customers.EXPECT().VehicleByPlate(mock.Anything, garageID, actorID, customerID, "51B-222.22").Return(usecase.VehicleView{}, errBoom)

	_, err = uc.Create(t.Context(), typed())
	requireApp(t, err, apperror.CodeInternal, "")
}

func TestCreateRefusesWhatTheCustomerModuleRefuses(t *testing.T) {
	t.Parallel()

	arrange := func(t *testing.T) (*usecase.UseCase, *deps) {
		t.Helper()

		uc, d := newUseCase(t)
		d.beforeLock()
		d.lockedDay(1)
		d.slotWithTaken(0)

		return uc, d
	}

	uc, d := arrange(t)
	d.Customers.EXPECT().Vehicle(mock.Anything, garageID, vehicleID).Return(usecase.VehicleView{}, domain.ErrVehicleNotFound)

	_, err := uc.Create(t.Context(), createRequest())
	requireApp(t, err, apperror.CodeNotFound, "")

	uc, d = arrange(t)
	d.Customers.EXPECT().Vehicle(mock.Anything, garageID, vehicleID).Return(usecase.VehicleView{ID: vehicleID, CustomerID: customerID}, nil)

	_, err = uc.Create(t.Context(), createRequest())
	requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonVehicleInactive)
	require.ErrorIs(t, err, domain.ErrVehicleInactive)

	uc, d = arrange(t)
	d.Customers.EXPECT().Vehicle(mock.Anything, garageID, vehicleID).Return(
		usecase.VehicleView{ID: vehicleID, CustomerID: "99999999-9999-9999-9999-999999999999", Plate: "x", Active: true}, nil)

	_, err = uc.Create(t.Context(), createRequest())
	requireField(t, err, "vehicleId")

	uc, d = arrange(t)
	d.Customers.EXPECT().Vehicle(mock.Anything, garageID, vehicleID).Return(vios(), nil)
	d.Customers.EXPECT().Customer(mock.Anything, garageID, customerID).Return(usecase.CustomerView{}, domain.ErrCustomerNotFound)

	_, err = uc.Create(t.Context(), createRequest())
	requireApp(t, err, apperror.CodeNotFound, "")

	uc, d = arrange(t)
	d.Customers.EXPECT().Vehicle(mock.Anything, garageID, vehicleID).Return(vios(), nil)
	d.Customers.EXPECT().Customer(mock.Anything, garageID, customerID).Return(usecase.CustomerView{ID: customerID}, nil)

	_, err = uc.Create(t.Context(), createRequest())
	requireApp(t, err, apperror.CodeFailedPrecondition, "")
	assert.ErrorIs(t, err, domain.ErrCustomerInactive)
}

func TestCreateRefusesWhatTheCatalogueAndTheStoreRefuse(t *testing.T) {
	t.Parallel()

	uc, d := newUseCase(t)
	d.Jobs.EXPECT().CheckActive(mock.Anything, garageID, []string{jobID}).Return(domain.ErrJobNotFound)

	_, err := uc.Create(t.Context(), createRequest())
	requireField(t, err, "jobIds")

	uc, d = newUseCase(t)
	d.Jobs.EXPECT().CheckActive(mock.Anything, garageID, []string{jobID}).Return(domain.ErrJobInactive)

	_, err = uc.Create(t.Context(), createRequest())
	requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonJobInactive)

	uc, d = newUseCase(t)
	d.Jobs.EXPECT().CheckActive(mock.Anything, garageID, []string{jobID}).Return(nil)
	d.Garages.EXPECT().Timezone(mock.Anything, garageID).Return("", errBoom)

	_, err = uc.Create(t.Context(), createRequest())
	requireApp(t, err, apperror.CodeInternal, "")

	uc, d = newUseCase(t)
	d.Jobs.EXPECT().CheckActive(mock.Anything, garageID, []string{jobID}).Return(nil)
	d.timezone(zoneName)
	d.Repo.EXPECT().GetSettings(mock.Anything, garageID).Return(domain.Settings{}, errBoom)

	_, err = uc.Create(t.Context(), createRequest())
	requireApp(t, err, apperror.CodeInternal, "")

	uc, d = newUseCase(t)
	d.beforeLock()
	d.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(errBoom)

	_, err = uc.Create(t.Context(), createRequest())
	requireApp(t, err, apperror.CodeInternal, "")

	uc, d = newUseCase(t)
	d.beforeLock()
	d.lockedDay(1)
	d.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, errBoom)

	_, err = uc.Create(t.Context(), createRequest())
	requireApp(t, err, apperror.CodeInternal, "")

	uc, d = newUseCase(t)
	d.beforeLock()
	d.lockedDay(1)
	d.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil)
	d.Repo.EXPECT().HeldIntervals(mock.Anything, garageID, mock.Anything, mock.Anything, mock.Anything, "").Return(nil, errBoom)

	_, err = uc.Create(t.Context(), createRequest())
	requireApp(t, err, apperror.CodeInternal, "")

	uc, d = newUseCase(t)
	d.beforeLock()
	d.lockedDay(1)
	d.slotWithTaken(0)
	d.Customers.EXPECT().Vehicle(mock.Anything, garageID, vehicleID).Return(vios(), nil)
	d.Customers.EXPECT().Customer(mock.Anything, garageID, customerID).Return(an(), nil)
	d.Repo.EXPECT().CreateBooking(mock.Anything, mock.Anything).Return(errBoom)

	_, err = uc.Create(t.Context(), createRequest())
	requireApp(t, err, apperror.CodeInternal, "")

	uc, d = newUseCase(t)
	d.beforeLock()
	d.lockedDay(1)
	d.slotWithTaken(0)
	d.Customers.EXPECT().Vehicle(mock.Anything, garageID, vehicleID).Return(vios(), nil)
	d.Customers.EXPECT().Customer(mock.Anything, garageID, customerID).Return(an(), nil)
	d.Repo.EXPECT().CreateBooking(mock.Anything, mock.Anything).Return(nil)
	d.Audit.EXPECT().Record(mock.Anything, mock.Anything).Return(errBoom)

	_, err = uc.Create(t.Context(), createRequest())
	requireApp(t, err, apperror.CodeInternal, "")
}

// afterwards expects the read of the saved booking's view.
func (d *deps) afterwards() {
	d.timezone(zoneName)
	d.settings(shop())
}

func TestTransitions(t *testing.T) {
	t.Parallel()

	type action func(uc *usecase.UseCase) (usecase.BookingView, error)

	for name, tc := range map[string]struct {
		from   domain.Status
		to     domain.Status
		action string
		do     action
	}{
		"confirm": {domain.StatusRequested, domain.StatusConfirmed, usecase.ActionConfirmed, func(uc *usecase.UseCase) (usecase.BookingView, error) {
			return uc.Confirm(t.Context(), usecase.ConfirmRequest{GarageID: garageID, BookingID: bookingID, ActorID: actorID})
		}},
		"reject": {domain.StatusRequested, domain.StatusRejected, usecase.ActionRejected, func(uc *usecase.UseCase) (usecase.BookingView, error) {
			return uc.Reject(t.Context(), garageID, bookingID, actorID, " No technician ")
		}},
		"mark arrived": {domain.StatusConfirmed, domain.StatusArrived, usecase.ActionArrived, func(uc *usecase.UseCase) (usecase.BookingView, error) {
			return uc.MarkArrived(t.Context(), garageID, bookingID, actorID)
		}},
		"cancel": {domain.StatusConfirmed, domain.StatusCancelled, usecase.ActionCancelled, func(uc *usecase.UseCase) (usecase.BookingView, error) {
			return uc.Cancel(t.Context(), garageID, bookingID, actorID, "")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			uc, d := newUseCase(t)
			d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(tc.from), nil)
			d.Repo.EXPECT().SaveBooking(mock.Anything, mock.MatchedBy(func(b *domain.Booking) bool { return b.Status == tc.to })).Return(nil)

			if name == "confirm" {
				d.Customers.EXPECT().Customer(mock.Anything, garageID, customerID).Return(an(), nil)
			}

			d.audited(tc.action)
			d.afterwards()

			got, err := tc.do(uc)
			require.NoError(t, err)
			assert.Equal(t, tc.to, got.Status)
		})
	}
}

func TestMarkNoShowOnlyAfterTheStart(t *testing.T) {
	t.Parallel()

	uc, d := newUseCase(t)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(domain.StatusConfirmed), nil)

	_, err := uc.MarkNoShow(t.Context(), garageID, bookingID, actorID)
	requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonInvalidTransition)

	past := stored(domain.StatusConfirmed)
	past.StartsAt, past.EndsAt = now.Add(-2*time.Hour), now.Add(-time.Hour)

	uc, d = newUseCase(t)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(past, nil)
	d.Repo.EXPECT().SaveBooking(mock.Anything, mock.MatchedBy(func(b *domain.Booking) bool { return b.Status == domain.StatusNoShow })).Return(nil)
	d.audited(usecase.ActionNoShow)
	d.afterwards()

	got, err := uc.MarkNoShow(t.Context(), garageID, bookingID, actorID)
	require.NoError(t, err)
	assert.Equal(t, domain.StatusNoShow, got.Status)
}

func TestTransitionRefusals(t *testing.T) {
	t.Parallel()

	uc, d := newUseCase(t)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(domain.StatusRejected), nil)
	_, err := uc.MarkArrived(t.Context(), garageID, bookingID, actorID)
	requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonInvalidTransition)
	appErr := asApp(t, err)
	assert.Contains(t, appErr.Message, "rejected")

	uc, _ = newUseCase(t)
	_, err = uc.Confirm(t.Context(), usecase.ConfirmRequest{GarageID: garageID, BookingID: "not-an-id", ActorID: actorID})
	requireApp(t, err, apperror.CodeNotFound, "")

	uc, d = newUseCase(t)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(nil, domain.ErrBookingNotFound)
	_, err = uc.Confirm(t.Context(), usecase.ConfirmRequest{GarageID: garageID, BookingID: bookingID, ActorID: actorID})
	requireApp(t, err, apperror.CodeNotFound, "")

	uc, _ = newUseCase(t)
	_, err = uc.Reject(t.Context(), garageID, bookingID, actorID, "  ")
	requireField(t, err, "reason")

	uc, _ = newUseCase(t)
	_, err = uc.Cancel(t.Context(), garageID, bookingID, actorID, strings.Repeat("x", 501))
	requireField(t, err, "reason")

	uc, d = newUseCase(t)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(domain.StatusRequested), nil)
	d.Customers.EXPECT().Customer(mock.Anything, garageID, customerID).Return(an(), nil)
	d.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(errBoom)

	_, err = uc.Confirm(t.Context(), usecase.ConfirmRequest{GarageID: garageID, BookingID: bookingID, ActorID: actorID})
	requireApp(t, err, apperror.CodeInternal, "")

	uc, d = newUseCase(t)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(domain.StatusRequested), nil)
	d.Customers.EXPECT().Customer(mock.Anything, garageID, customerID).Return(an(), nil)
	d.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil)
	d.Audit.EXPECT().Record(mock.Anything, mock.Anything).Return(errBoom)

	_, err = uc.Confirm(t.Context(), usecase.ConfirmRequest{GarageID: garageID, BookingID: bookingID, ActorID: actorID})
	requireApp(t, err, apperror.CodeInternal, "")

	uc, d = newUseCase(t)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(domain.StatusRequested), nil)
	d.Customers.EXPECT().Customer(mock.Anything, garageID, customerID).Return(an(), nil)
	d.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil)
	d.audited(usecase.ActionConfirmed)
	d.Garages.EXPECT().Timezone(mock.Anything, garageID).Return("", errBoom)
	_, err = uc.Confirm(t.Context(), usecase.ConfirmRequest{GarageID: garageID, BookingID: bookingID, ActorID: actorID})
	requireApp(t, err, apperror.CodeInternal, "")

	uc, d = newUseCase(t)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(domain.StatusRequested), nil)
	d.Customers.EXPECT().Customer(mock.Anything, garageID, customerID).Return(an(), nil)
	d.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil)
	d.audited(usecase.ActionConfirmed)
	d.timezone(zoneName)
	d.Repo.EXPECT().GetSettings(mock.Anything, garageID).Return(domain.Settings{}, errBoom)
	_, err = uc.Confirm(t.Context(), usecase.ConfirmRequest{GarageID: garageID, BookingID: bookingID, ActorID: actorID})
	requireApp(t, err, apperror.CodeInternal, "")
}

func rescheduleRequest() usecase.RescheduleRequest {
	return usecase.RescheduleRequest{GarageID: garageID, BookingID: bookingID, ActorID: actorID, StartsAt: at(2, 14, 30)}
}

func TestRescheduleToAnotherDayLocksBothDaysInOrder(t *testing.T) {
	t.Parallel()

	uc, d := newUseCase(t)
	d.timezone(zoneName)
	d.settings(shop())
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(stored(domain.StatusConfirmed), nil)

	var order []time.Time

	d.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).RunAndReturn(
		func(_ context.Context, _ string, day time.Time) error { order = append(order, day); return nil })
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(domain.StatusConfirmed), nil)
	d.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, is(at(2, 0, 0)), is(at(3, 0, 0))).Return(nil, nil)
	d.Repo.EXPECT().HeldIntervals(mock.Anything, garageID, is(at(2, 14, 30)), is(at(2, 15, 30)), is(now), bookingID).Return(held(1), nil)
	d.Repo.EXPECT().SaveBooking(mock.Anything, mock.MatchedBy(func(b *domain.Booking) bool {
		return b.Status == domain.StatusConfirmed && b.StartsAt.Equal(at(2, 14, 30)) && b.RescheduledAt != nil && b.ReminderSentAt == nil
	})).Return(nil)
	d.audited(usecase.ActionRescheduled)
	d.timezone(zoneName)
	d.settings(shop())

	got, err := uc.Reschedule(t.Context(), rescheduleRequest())
	require.NoError(t, err)
	assert.True(t, got.StartsAt.Equal(at(2, 14, 30)))
	require.Len(t, order, 2)
	assert.True(t, order[0].Equal(at(1, 0, 0)) && order[1].Equal(at(2, 0, 0)), "the earlier day first: %v", order)
}

func TestRescheduleBackToAnEarlierDayStillLocksTheEarlierFirst(t *testing.T) {
	t.Parallel()

	booking := stored(domain.StatusRequested)
	booking.StartsAt, booking.EndsAt = at(5, 10, 0), at(5, 11, 0)

	uc, d := newUseCase(t)
	d.timezone(zoneName)
	d.settings(shop())
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(booking, nil)

	var order []time.Time

	d.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).RunAndReturn(
		func(_ context.Context, _ string, day time.Time) error { order = append(order, day); return nil })
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(booking, nil)
	d.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil)
	d.Repo.EXPECT().HeldIntervals(mock.Anything, garageID, mock.Anything, mock.Anything, mock.Anything, bookingID).Return(nil, nil)
	d.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil)
	d.audited(usecase.ActionRescheduled)
	d.afterwards()

	_, err := uc.Reschedule(t.Context(), rescheduleRequest())
	require.NoError(t, err)
	require.Len(t, order, 2)
	assert.True(t, order[0].Equal(at(2, 0, 0)) && order[1].Equal(at(5, 0, 0)), "the earlier day first: %v", order)
}

func TestRescheduleWithinTheSameDayLocksItOnce(t *testing.T) {
	t.Parallel()

	req := rescheduleRequest()
	req.StartsAt = at(1, 14, 30)

	uc, d := newUseCase(t)
	d.timezone(zoneName)
	d.settings(shop())
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(stored(domain.StatusConfirmed), nil)
	d.lockedDay(1)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(domain.StatusConfirmed), nil)
	d.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil)
	d.Repo.EXPECT().HeldIntervals(mock.Anything, garageID, mock.Anything, mock.Anything, mock.Anything, bookingID).Return(nil, nil)
	d.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil)
	d.audited(usecase.ActionRescheduled)
	d.afterwards()

	_, err := uc.Reschedule(t.Context(), req)
	require.NoError(t, err)
}

func TestRescheduleRefusals(t *testing.T) {
	t.Parallel()

	// arrange reads the rules, finds the booking, locks and reads it again.
	arrange := func(t *testing.T, status domain.Status) (*usecase.UseCase, *deps) {
		t.Helper()

		uc, d := newUseCase(t)
		d.timezone(zoneName)
		d.settings(shop())
		d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(stored(domain.StatusConfirmed), nil)
		d.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
		d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(status), nil)

		return uc, d
	}

	uc, d := arrange(t, domain.StatusConfirmed)
	d.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil)
	d.Repo.EXPECT().HeldIntervals(mock.Anything, garageID, mock.Anything, mock.Anything, mock.Anything, bookingID).Return(held(2), nil).Once()
	d.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil)
	d.Repo.EXPECT().HeldIntervals(mock.Anything, garageID, mock.Anything, mock.Anything, mock.Anything, bookingID).Return(nil, nil)

	_, err := uc.Reschedule(t.Context(), rescheduleRequest())
	requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonSlotFull)
	appErr := asApp(t, err)
	assert.NotEmpty(t, appErr.Details)

	uc, d = arrange(t, domain.StatusArrived)
	_, err = uc.Reschedule(t.Context(), rescheduleRequest())
	requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonInvalidTransition)

	_ = d

	req := rescheduleRequest()
	req.StartsAt = time.Time{}
	uc, _ = newUseCase(t)
	_, err = uc.Reschedule(t.Context(), req)
	requireField(t, err, "startsAt")

	req = rescheduleRequest()
	req.StartsAt = at(2, 14, 45)
	uc, d = arrange(t, domain.StatusConfirmed)
	d.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil)

	_, err = uc.Reschedule(t.Context(), req)
	requireField(t, err, "startsAt")
}

func TestRescheduleOverbookedWithTheFlag(t *testing.T) {
	t.Parallel()

	req := rescheduleRequest()
	req.Overbook = true

	uc, d := newUseCase(t)
	d.timezone(zoneName)
	d.settings(shop())
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(stored(domain.StatusConfirmed), nil)
	d.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(domain.StatusConfirmed), nil)
	d.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil)
	d.Repo.EXPECT().HeldIntervals(mock.Anything, garageID, mock.Anything, mock.Anything, mock.Anything, bookingID).Return(held(5), nil)
	d.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil)
	d.audited(usecase.ActionRescheduled)
	d.afterwards()

	_, err := uc.Reschedule(t.Context(), req)
	require.NoError(t, err)
}

func TestRescheduleFailures(t *testing.T) {
	t.Parallel()

	uc, d := newUseCase(t)
	d.Garages.EXPECT().Timezone(mock.Anything, garageID).Return("", errBoom)

	_, err := uc.Reschedule(t.Context(), rescheduleRequest())
	requireApp(t, err, apperror.CodeInternal, "")

	uc, d = newUseCase(t)
	d.timezone(zoneName)
	d.settings(shop())
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(nil, domain.ErrBookingNotFound)

	_, err = uc.Reschedule(t.Context(), rescheduleRequest())
	requireApp(t, err, apperror.CodeNotFound, "")

	uc, d = newUseCase(t)
	d.timezone(zoneName)
	d.settings(shop())
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(stored(domain.StatusConfirmed), nil)
	d.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(errBoom)

	_, err = uc.Reschedule(t.Context(), rescheduleRequest())
	requireApp(t, err, apperror.CodeInternal, "")

	uc, d = newUseCase(t)
	d.timezone(zoneName)
	d.settings(shop())
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(stored(domain.StatusConfirmed), nil)
	d.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(nil, domain.ErrBookingNotFound)

	_, err = uc.Reschedule(t.Context(), rescheduleRequest())
	requireApp(t, err, apperror.CodeNotFound, "")
}

func TestListAndGet(t *testing.T) {
	t.Parallel()

	inside, outside := stored(domain.StatusConfirmed), stored(domain.StatusConfirmed)
	outside.StartsAt, outside.EndsAt = at(1, 17, 0), at(1, 18, 0)

	uc, d := newUseCase(t)
	d.timezone(zoneName)
	d.settings(shop())
	d.Repo.EXPECT().ListBookings(mock.Anything, garageID, is(at(1, 0, 0)), is(at(8, 0, 0)), domain.Status("")).
		Return([]*domain.Booking{inside, outside}, nil)

	res, err := uc.List(t.Context(), garageID, "2026-12-03", "2026-12-10", "")
	require.NoError(t, err)
	require.Len(t, res.Bookings, 2)
	assert.False(t, res.Bookings[0].OutsideWorkingHours)
	assert.True(t, res.Bookings[1].OutsideWorkingHours, "17:00 to 18:00 does not fit the hours")
	assert.Equal(t, zoneName, res.Timezone)

	uc, d = newUseCase(t)
	d.timezone(zoneName)
	d.settings(shop())
	d.Repo.EXPECT().ListBookings(mock.Anything, garageID, mock.Anything, is(at(63, 0, 0)), domain.StatusRequested).Return(nil, nil)
	_, err = uc.List(t.Context(), garageID, "2026-12-03", "2027-02-03", domain.StatusRequested)
	require.NoError(t, err, "62 days are allowed")

	uc, d = newUseCase(t)
	d.timezone(zoneName)

	_, err = uc.List(t.Context(), garageID, "2026-12-03", "2027-02-04", "")
	requireField(t, err, "to")

	uc, _ = newUseCase(t)
	_, err = uc.List(t.Context(), garageID, "2026-12-03", "2026-12-10", "expired")
	requireField(t, err, "status")

	uc, d = newUseCase(t)
	d.Garages.EXPECT().Timezone(mock.Anything, garageID).Return("", errBoom)
	_, err = uc.List(t.Context(), garageID, "2026-12-03", "2026-12-10", "")
	requireApp(t, err, apperror.CodeInternal, "")

	uc, d = newUseCase(t)
	d.timezone(zoneName)
	d.Repo.EXPECT().GetSettings(mock.Anything, garageID).Return(domain.Settings{}, errBoom)
	_, err = uc.List(t.Context(), garageID, "2026-12-03", "2026-12-10", "")
	requireApp(t, err, apperror.CodeInternal, "")

	uc, d = newUseCase(t)
	d.timezone(zoneName)
	d.settings(shop())
	d.Repo.EXPECT().ListBookings(mock.Anything, garageID, mock.Anything, mock.Anything, mock.Anything).Return(nil, errBoom)
	_, err = uc.List(t.Context(), garageID, "2026-12-03", "2026-12-10", "")
	requireApp(t, err, apperror.CodeInternal, "")

	uc, d = newUseCase(t)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(inside, nil)
	d.afterwards()

	got, err := uc.Get(t.Context(), garageID, bookingID)
	require.NoError(t, err)
	assert.Equal(t, bookingID, got.ID)

	uc, d = newUseCase(t)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(nil, domain.ErrBookingNotFound)
	_, err = uc.Get(t.Context(), garageID, bookingID)
	requireApp(t, err, apperror.CodeNotFound, "")
}

func TestAViewWarnsOnlyWhileStaffCanActOnIt(t *testing.T) {
	t.Parallel()

	for status, want := range map[domain.Status]bool{
		domain.StatusRequested: true, domain.StatusConfirmed: true, domain.StatusArrived: false, domain.StatusConverted: false,
		domain.StatusCancelled: false, domain.StatusRejected: false, domain.StatusNoShow: false,
	} {
		late := stored(status)
		late.StartsAt, late.EndsAt = at(1, 17, 0), at(1, 18, 0) // past the end of the afternoon range

		uc, d := newUseCase(t)
		d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(late, nil)
		d.afterwards()

		got, err := uc.Get(t.Context(), garageID, bookingID)
		require.NoError(t, err)
		assert.Equal(t, want, got.OutsideWorkingHours, status)
	}
}

func TestCreateKeepsACustomerCopyWithinTheColumnsOfABooking(t *testing.T) {
	t.Parallel()

	long := an()
	long.Name = strings.Repeat("Nguyễn ", 30) // 210 characters; a customer may have 255

	car := vios()
	car.Plate = strings.Repeat("5", 25)

	uc, d := newUseCase(t)
	d.beforeLock()
	d.lockedDay(1)
	d.slotWithTaken(0)
	d.Customers.EXPECT().Vehicle(mock.Anything, garageID, vehicleID).Return(car, nil)
	d.Customers.EXPECT().Customer(mock.Anything, garageID, customerID).Return(long, nil)
	d.Repo.EXPECT().CreateBooking(mock.Anything, mock.MatchedBy(func(b *domain.Booking) bool {
		return len([]rune(b.ContactName)) == 100 && strings.HasPrefix(long.Name, b.ContactName) && len(b.VehiclePlate) == 20
	})).Return(nil)
	d.audited(usecase.ActionCreated)

	_, err := uc.Create(t.Context(), createRequest())
	require.NoError(t, err)
}

func TestCreateTreatsOneJobInTwoLetterCasesAsOne(t *testing.T) {
	t.Parallel()

	req := createRequest()
	req.JobIDs = []string{strings.ToUpper(jobID), jobID, "66666666-6666-6666-6666-66666666666A"}

	uc, d := newUseCase(t)
	d.Jobs.EXPECT().CheckActive(mock.Anything, garageID, []string{jobID, "66666666-6666-6666-6666-66666666666a"}).Return(domain.ErrJobNotFound)

	_, err := uc.Create(t.Context(), req)
	requireField(t, err, "jobIds")
}
