package booking_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	bookingv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/booking/v1"
	commonv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/common/v1"
	customerv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/customer/v1"
	licensev1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/license/v1"
	tenantv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/tenant/v1"

	"github.com/viettechno/vietgara-backend/testing/blackbox/fixture"
)

// Scenario: E2E-BKG-008: a customer's e-mail is unique per garage, compared
// without case, on create and on update; another garage may use the same one.
func TestCustomerEmailIsUniquePerGarage(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	a := fixture.NewBusiness(t, "bkg008-a")
	b := fixture.NewBusiness(t, "bkg008-b")
	email := fixture.UniqueEmail(t, "bkg008")

	an, err := a.Owner.API.CreateCustomer(ctx, a.GarageID, &customerv1.Customer{FullName: "QA An Nguyen", Email: &email, PersonalDataConsent: true})
	require.NoError(t, err)

	// The same address in another case, with a new name and phone.
	mixed, phone := mixedCase(email), fixture.UniquePhone()
	_, err = a.Owner.API.CreateCustomer(ctx, a.GarageID, &customerv1.Customer{FullName: "QA Copy", Email: &mixed, Phone: &phone})
	fixture.RequireAPIError(t, err, http.StatusConflict, "CUSTOMER_EMAIL_EXISTS")

	// A second customer with another address changes to the first one's.
	other := fixture.UniqueEmail(t, "bkg008-binh")
	binh, err := a.Owner.API.CreateCustomer(ctx, a.GarageID, &customerv1.Customer{FullName: "QA Binh Tran", Email: &other})
	require.NoError(t, err)

	_, err = a.Owner.API.UpdateCustomer(ctx, a.GarageID, binh.GetId(), &customerv1.Customer{Email: &mixed}, "email")
	fixture.RequireAPIError(t, err, http.StatusConflict, "CUSTOMER_EMAIL_EXISTS")

	kept, err := a.Owner.API.GetCustomer(ctx, a.GarageID, binh.GetId())
	require.NoError(t, err)
	assert.Equal(t, other, kept.GetEmail(), "she keeps her old address")

	// A customer may change the case of their own address.
	same, err := a.Owner.API.UpdateCustomer(ctx, a.GarageID, an.GetId(), &customerv1.Customer{Email: &mixed}, "email")
	require.NoError(t, err)
	assert.Equal(t, email, same.GetEmail(), "an e-mail is stored lower-cased")

	// The rule is per garage.
	_, err = b.Owner.API.CreateCustomer(ctx, b.GarageID, &customerv1.Customer{FullName: "QA Elsewhere", Email: &email})
	require.NoError(t, err)

	// A deleted customer's address is free again.
	require.NoError(t, a.Owner.API.DeleteCustomer(ctx, a.GarageID, binh.GetId()))

	_, err = a.Owner.API.CreateCustomer(ctx, a.GarageID, &customerv1.Customer{FullName: "QA Binh Again", Email: &other})
	require.NoError(t, err)
}

func mixedCase(email string) string {
	out := []byte(email)
	for i := range out {
		if i%2 == 0 && out[i] >= 'a' && out[i] <= 'z' {
			out[i] -= 'a' - 'A'
		}
	}

	return string(out)
}

// switchToPlan creates, as the platform admin, a plan that excludes the given
// features, and puts the owner on it.
func switchToPlan(t *testing.T, owner *fixture.Actor, label string, excluded ...licensev1.Feature) *licensev1.Plan {
	t.Helper()

	admin := fixture.PlatformAdmin(t)

	plan, err := admin.API.CreatePlan(t.Context(), &licensev1.Plan{
		Code: fixture.UniquePlanCode(label), Name: "QA " + label, Price: 1_000_000, Currency: "VND",
		BillingCycle: licensev1.BillingCycle_BILLING_CYCLE_YEARLY,
		Limits:       &licensev1.PlanLimits{MaxGarages: 2, MaxStaff: 10, MaxTransactionsPerDay: 50},
		IsPublic:     true, IsActive: true, ExcludedFeatures: excluded,
	})
	require.NoError(t, err)
	fixture.RetirePlanAfterTest(t, admin, plan.GetId())
	fixture.SwitchPlanByID(t, owner, plan.GetId(), plan.GetName())

	return plan
}

// Scenario: E2E-BKG-010: the trial includes booking; on a plan that excludes
// it every staff booking call, reads and writes alike, answers 402
// FEATURE_NOT_IN_PLAN while the garage's core work goes on; the bookings are
// kept, hidden, and come back when a plan that includes booking is approved.
func TestAPlanWithoutBookingRefusesTheStaffCalls(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg010")
	api := k.Owner.API
	day := workingDay(0)

	entitlements, err := api.GetGarageEntitlements(ctx, k.GarageID)
	require.NoError(t, err)
	assert.Contains(t, entitlements.GetFeatures(), licensev1.Feature_FEATURE_BOOKING, "the trial includes booking")

	booking := k.mustBook(t, at(day, 10, 0))

	without := switchToPlan(t, k.Owner, "bkg010-no-booking", licensev1.Feature_FEATURE_BOOKING)
	assert.NotContains(t, without.GetFeatures(), licensev1.Feature_FEATURE_BOOKING)

	entitlements, err = api.GetGarageEntitlements(ctx, k.GarageID)
	require.NoError(t, err, "the entitlements stay readable")
	assert.NotContains(t, entitlements.GetFeatures(), licensev1.Feature_FEATURE_BOOKING)

	notInPlan := func(err error) {
		t.Helper()

		fixture.RequireAPIError(t, err, http.StatusPaymentRequired, "FEATURE_NOT_IN_PLAN")
		assert.Contains(t, err.Error(), "not included in your plan")
	}

	_, err = api.GetBookingSettings(ctx, k.GarageID)
	notInPlan(err)

	_, err = api.UpdateBookingSettings(ctx, k.GarageID, shopSettings("qa-no-booking"))
	notInPlan(err)

	_, err = api.ListBlockedPeriods(ctx, k.GarageID, false)
	notInPlan(err)

	_, err = api.ListBookingSlots(ctx, k.GarageID, dateOf(day), next(day))
	notInPlan(err)

	_, err = api.ListBookings(ctx, k.GarageID, dateOf(day), next(day), bookingv1.BookingStatus_BOOKING_STATUS_UNSPECIFIED)
	notInPlan(err)

	_, err = api.GetBooking(ctx, k.GarageID, booking.GetId())
	notInPlan(err)

	_, err = k.book(t, api, at(day, 11, 0), false)
	notInPlan(err)

	_, err = api.MarkBookingArrived(ctx, k.GarageID, booking.GetId())
	notInPlan(err)

	// Core work is not affected.
	_, err = api.ListCustomers(ctx, k.GarageID)
	require.NoError(t, err)

	// Back on a plan that includes booking, everything is as it was.
	with := switchToPlan(t, k.Owner, "bkg010-with-booking", licensev1.Feature_FEATURE_REPORTS)
	assert.Contains(t, with.GetFeatures(), licensev1.Feature_FEATURE_BOOKING)

	back, err := api.GetBooking(ctx, k.GarageID, booking.GetId())
	require.NoError(t, err)
	assert.Equal(t, confirmed, back.GetStatus())

	list, err := api.ListBookings(ctx, k.GarageID, dateOf(day), next(day), bookingv1.BookingStatus_BOOKING_STATUS_UNSPECIFIED)
	require.NoError(t, err)
	assert.Len(t, list.GetData(), 1, "the booking is shown again")
}

// Scenario: E2E-BKG-011 (partial): the booking permissions. The Service Advisor
// reads and writes bookings but cannot change the settings (garage.write); the
// Accountant reads; the Technician has no booking permission; a custom role
// can hold read or write alone; the Manager does everything. Convert and its
// quote.write rule are Release 14.2.
func TestBookingPermissions(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg011")
	day := workingDay(0)
	existing := k.waiting(t, at(day, 9, 0))

	role := func(name string, permissions ...tenantv1.Permission) string {
		t.Helper()

		r, err := k.Owner.API.CreateRole(ctx, &tenantv1.Role{Name: name + " " + uuid.NewString()[:6], Permissions: permissions})
		require.NoError(t, err)

		g, err := k.Owner.API.CreateStaffGroup(ctx, k.GarageID, &tenantv1.StaffGroup{Name: r.GetName(), RoleId: r.GetId()})
		require.NoError(t, err)

		return g.GetName()
	}

	switchToPlan(t, k.Owner, "bkg011-staff") // the trial allows 5 staff; the test needs 7

	viewer := k.AddStaff(t, role("QA Booking Viewer", tenantv1.Permission_PERMISSION_BOOKING_READ))
	writer := k.AddStaff(t, role("QA Booking Writer", tenantv1.Permission_PERMISSION_BOOKING_WRITE))
	advisor := k.AddStaff(t, "Service Advisor")
	accountant := k.AddStaff(t, "Accountant")
	technician := k.AddStaff(t, "Technician")
	inventory := k.AddStaff(t, "Inventory Staff")
	manager := k.AddStaff(t, "Manager")

	readsBookings := func(a *fixture.Actor) error {
		_, err := a.API.ListBookings(ctx, k.GarageID, dateOf(day), next(day), bookingv1.BookingStatus_BOOKING_STATUS_UNSPECIFIED)

		return err
	}

	// A write permission includes the read of its module.
	for name, a := range map[string]*fixture.Actor{"viewer": viewer, "writer": writer, "advisor": advisor, "accountant": accountant, "manager": manager} {
		require.NoError(t, readsBookings(a), name)

		_, err := a.API.ListBookingSlots(ctx, k.GarageID, dateOf(day), next(day))
		require.NoError(t, err, name)
	}

	for name, a := range map[string]*fixture.Actor{"technician": technician, "inventory staff": inventory} {
		fixture.RequireAPIError(t, readsBookings(a), http.StatusForbidden, "PERMISSION_DENIED")
		assert.NotEmpty(t, name)
	}

	// Writing needs booking.write.
	for name, a := range map[string]*fixture.Actor{"viewer": viewer, "accountant": accountant, "technician": technician} {
		_, err := k.book(t, a.API, at(day, 10, 0), false)
		fixture.RequireAPIError(t, err, http.StatusForbidden, "PERMISSION_DENIED")

		_, err = a.API.ConfirmBooking(ctx, k.GarageID, existing.GetId())
		fixture.RequireAPIError(t, err, http.StatusForbidden, "PERMISSION_DENIED")
		assert.NotEmpty(t, name)
	}

	confirmedBy, err := advisor.API.ConfirmBooking(ctx, k.GarageID, existing.GetId())
	require.NoError(t, err)
	assert.Equal(t, confirmed, confirmedBy.GetStatus())

	_, err = k.book(t, writer.API, at(day, 10, 0), false)
	require.NoError(t, err, "booking.write alone creates")

	_, err = k.book(t, advisor.API, at(day, 11, 0), false)
	require.NoError(t, err)

	_, err = k.book(t, manager.API, at(day, 13, 30), false)
	require.NoError(t, err)

	// The settings and the blocked periods need garage.write: the manager has it,
	// the advisor does not; any member reads them.
	for name, a := range map[string]*fixture.Actor{"advisor": advisor, "accountant": accountant, "viewer": viewer, "technician": technician} {
		_, err := a.API.GetBookingSettings(ctx, k.GarageID)
		require.NoError(t, err, name)

		_, err = a.API.ListBlockedPeriods(ctx, k.GarageID, false)
		require.NoError(t, err, name)

		_, err = a.API.UpdateBookingSettings(ctx, k.GarageID, shopSettings(k.GetSlug(t)))
		fixture.RequireAPIError(t, err, http.StatusForbidden, "PERMISSION_DENIED")
	}

	_, err = manager.API.UpdateBookingSettings(ctx, k.GarageID, shopSettings(k.GetSlug(t)))
	require.NoError(t, err)

	_, err = manager.API.ListBlockedPeriods(ctx, k.GarageID, false)
	require.NoError(t, err)
}

// Scenario: E2E-BKG-012: bookings are isolated per garage: another owner sees
// none of them, whichever way they ask.
func TestBookingsAreIsolatedPerGarage(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg012")
	intruder := fixture.NewBusiness(t, "bkg012-owner2")
	day := workingDay(0)
	booking := k.mustBook(t, at(day, 10, 0))

	// The intruder's own garage shows nothing of it.
	mine, err := intruder.Owner.API.ListBookings(ctx, intruder.GarageID, dateOf(day), next(day), bookingv1.BookingStatus_BOOKING_STATUS_UNSPECIFIED)
	require.NoError(t, err)
	assert.Empty(t, mine.GetData())

	// Asking for the booking by its id in their own garage: not found.
	_, err = intruder.Owner.API.GetBooking(ctx, intruder.GarageID, booking.GetId())
	fixture.RequireAPIError(t, err, http.StatusNotFound, "")

	_, err = intruder.Owner.API.ConfirmBooking(ctx, intruder.GarageID, booking.GetId())
	fixture.RequireAPIError(t, err, http.StatusNotFound, "")

	// Asking in the other garage is refused.
	_, err = intruder.Owner.API.ListBookings(ctx, k.GarageID, dateOf(day), next(day), bookingv1.BookingStatus_BOOKING_STATUS_UNSPECIFIED)
	fixture.RequireAPIError(t, err, http.StatusForbidden, "GARAGE_ACCESS_DENIED")

	_, err = intruder.Owner.API.GetBooking(ctx, k.GarageID, booking.GetId())
	fixture.RequireAPIError(t, err, http.StatusForbidden, "GARAGE_ACCESS_DENIED")

	_, err = intruder.Owner.API.GetBookingSettings(ctx, k.GarageID)
	fixture.RequireAPIError(t, err, http.StatusForbidden, "GARAGE_ACCESS_DENIED")

	_, err = intruder.Owner.API.ListBookingSlots(ctx, k.GarageID, dateOf(day), next(day))
	fixture.RequireAPIError(t, err, http.StatusForbidden, "GARAGE_ACCESS_DENIED")

	_, err = k.book(t, intruder.Owner.API, at(day, 11, 0), false)
	fixture.RequireAPIError(t, err, http.StatusForbidden, "GARAGE_ACCESS_DENIED")

	// The settings are theirs alone.
	theirs, err := intruder.Owner.API.GetBookingSettings(ctx, intruder.GarageID)
	require.NoError(t, err)
	assert.False(t, theirs.GetEnabled(), "a garage that never saved settings has booking off")
	assert.Empty(t, theirs.GetSlug())
}

// Scenario: E2E-BKG-045: a customer or vehicle with a booking is deactivated,
// not deleted, and the booking keeps its link; one nothing refers to is
// deleted. The dry run says which beforehand.
func TestCustomerAndVehicleWithBookingsAreDeactivated(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg045")
	api := k.Owner.API
	day := workingDay(0)

	// A customer and vehicle that nothing refers to are deleted.
	plain, err := api.CreateCustomer(ctx, k.GarageID, &customerv1.Customer{FullName: "QA Customer Plain"})
	require.NoError(t, err)

	plainCar, err := api.CreateVehicle(ctx, k.GarageID, &customerv1.Vehicle{CustomerId: plain.GetId(), LicensePlate: "32K-045.46"})
	require.NoError(t, err)
	require.NotEmpty(t, plainCar.GetId())

	outcome, err := api.DeleteCustomerOutcome(ctx, k.GarageID, plain.GetId(), false)
	require.NoError(t, err)
	assert.Equal(t, commonv1.DeleteOutcome_DELETE_OUTCOME_DELETED, outcome)

	// The booked customer is deactivated: the dry run says so, the real delete does it.
	booked, err := api.CreateCustomer(ctx, k.GarageID, &customerv1.Customer{FullName: "QA Customer Booked"})
	require.NoError(t, err)

	bookedCar, err := api.CreateVehicle(ctx, k.GarageID, &customerv1.Vehicle{CustomerId: booked.GetId(), LicensePlate: "32H-045.45"})
	require.NoError(t, err)

	req := k.request(at(day, 10, 0), false)
	req.CustomerId, req.VehicleId = booked.GetId(), bookedCar.GetId()

	booking, err := api.WithIdempotencyKey(uuid.NewString()).CreateBooking(ctx, k.GarageID, req)
	require.NoError(t, err)

	// The vehicle is deactivated, not deleted, while the booking refers to it.
	outcome, err = api.DeleteVehicleOutcome(ctx, k.GarageID, bookedCar.GetId(), true)
	require.NoError(t, err)
	assert.Equal(t, commonv1.DeleteOutcome_DELETE_OUTCOME_DEACTIVATED, outcome, "the dry run says what will happen")

	outcome, err = api.DeleteCustomerOutcome(ctx, k.GarageID, booked.GetId(), true)
	require.NoError(t, err)
	assert.Equal(t, commonv1.DeleteOutcome_DELETE_OUTCOME_DEACTIVATED, outcome)

	still, err := api.GetCustomer(ctx, k.GarageID, booked.GetId())
	require.NoError(t, err)
	assert.True(t, still.GetIsActive(), "a dry run changes nothing")

	outcome, err = api.DeleteCustomerOutcome(ctx, k.GarageID, booked.GetId(), false)
	require.NoError(t, err)
	assert.Equal(t, commonv1.DeleteOutcome_DELETE_OUTCOME_DEACTIVATED, outcome)

	deactivated, err := api.GetCustomer(ctx, k.GarageID, booked.GetId())
	require.NoError(t, err)
	assert.False(t, deactivated.GetIsActive())

	outcome, err = api.DeleteVehicleOutcome(ctx, k.GarageID, bookedCar.GetId(), false)
	require.NoError(t, err)
	assert.Equal(t, commonv1.DeleteOutcome_DELETE_OUTCOME_DEACTIVATED, outcome)

	car, err := api.GetVehicle(ctx, k.GarageID, bookedCar.GetId())
	require.NoError(t, err)
	assert.False(t, car.GetIsActive())

	// The booking keeps its customer, its vehicle and their details.
	got, err := api.GetBooking(ctx, k.GarageID, booking.GetId())
	require.NoError(t, err)
	assert.Equal(t, booked.GetId(), got.GetCustomerId())
	assert.Equal(t, bookedCar.GetId(), got.GetVehicleId())
	assert.Equal(t, "QA Customer Booked", got.GetContactName())
	assert.Equal(t, "32H-045.45", got.GetVehiclePlate())

	// The pickers do not offer them, and a new booking for them is refused.
	list, err := api.ListCustomers(ctx, k.GarageID)
	require.NoError(t, err)

	for _, c := range list {
		assert.NotEqual(t, booked.GetId(), c.GetId())
	}

	_, err = api.WithIdempotencyKey(uuid.NewString()).CreateBooking(ctx, k.GarageID, req)
	fixture.RequireAPIError(t, err, http.StatusConflict, "")

	// Staff can reactivate them.
	_, err = api.ActivateCustomer(ctx, k.GarageID, booked.GetId())
	require.NoError(t, err)

	_, err = api.ActivateVehicle(ctx, k.GarageID, bookedCar.GetId())
	require.NoError(t, err)
}

// Scenario: E2E-BKG-045 (partial): a job that a booking names is deactivated,
// not deleted, as one a quote line came from is (FR-CAT-07); a job nothing
// refers to is deleted. The customer and vehicle parts of the scenario are in
// the test above.
func TestJobWithABookingIsDeactivatedNotDeleted(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg045-job")
	api := k.Owner.API
	booking := k.mustBook(t, at(workingDay(0), 10, 0))

	preview, err := api.DeleteJob(ctx, k.GarageID, k.JobID, true)
	require.NoError(t, err)
	assert.Equal(t, commonv1.DeleteOutcome_DELETE_OUTCOME_DEACTIVATED, preview.GetOutcome(), "the dry run says so")

	deleted, err := api.DeleteJob(ctx, k.GarageID, k.JobID, false)
	require.NoError(t, err)
	assert.Equal(t, commonv1.DeleteOutcome_DELETE_OUTCOME_DEACTIVATED, deleted.GetOutcome())

	job, err := api.GetJob(ctx, k.GarageID, k.JobID)
	require.NoError(t, err)
	assert.False(t, job.GetIsActive())

	got, err := api.GetBooking(ctx, k.GarageID, booking.GetId())
	require.NoError(t, err)
	assert.Equal(t, []string{k.JobID}, got.GetJobIds(), "the booking keeps its job")
}
