package booking_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	bookingv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/booking/v1"
	cataloguev1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/catalogue/v1"
	customerv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/customer/v1"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/viettechno/vietgara-backend/testing/blackbox/client"
	"github.com/viettechno/vietgara-backend/testing/blackbox/fixture"
	"github.com/viettechno/vietgara-backend/testing/blackbox/timeshift"
)

// Scenario: E2E-BKG-005: a manual booking over capacity is refused unless staff
// give the explicit overbooking choice; the calendar then shows the slot with
// more bookings than its capacity. A manual booking takes an Idempotency-Key,
// and a retry with the same key gives the same booking.
func TestManualBookingOverCapacityNeedsOverbooking(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg005")
	day := workingDay(0)
	start := at(day, 14, 30)

	k.mustBook(t, start)
	k.mustBook(t, start)

	_, err := k.book(t, k.Owner.API, start, false)
	fixture.RequireAPIError(t, err, http.StatusConflict, "BOOKING_SLOT_FULL")
	assert.NotEmpty(t, client.AsAPIError(err).Details, "the form offers the next free starts")

	key := uuid.NewString()
	over, err := k.Owner.API.WithIdempotencyKey(key).CreateBooking(ctx, k.GarageID, k.request(start, true))
	require.NoError(t, err)
	assert.Equal(t, bookingv1.BookingStatus_BOOKING_STATUS_CONFIRMED, over.GetStatus())
	assert.Equal(t, "Pulls to the left", over.GetDescription())
	assert.Equal(t, []string{k.JobID}, over.GetJobIds())
	assert.Equal(t, k.CustomerID, over.GetCustomerId())
	assert.Equal(t, k.VehicleID, over.GetVehicleId())
	assert.NotEmpty(t, over.GetVehiclePlate())
	assert.NotNil(t, over.GetConfirmedAt())
	assert.Equal(t, "none", over.GetReminderChannel(), "the customer has no e-mail address")

	slot := k.slotAt(t, start)
	assert.EqualValues(t, 3, slot.GetTaken(), "three bookings")
	assert.EqualValues(t, 2, slot.GetCapacity(), "against a capacity of 2")

	again, err := k.Owner.API.WithIdempotencyKey(key).CreateBooking(ctx, k.GarageID, k.request(start, true))
	require.NoError(t, err)
	assert.Equal(t, over.GetId(), again.GetId(), "the same key gives the same booking")
	assert.EqualValues(t, 3, k.slotAt(t, start).GetTaken(), "and no new one")

	_, err = k.Owner.API.CreateBooking(ctx, k.GarageID, k.request(start, true))
	fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "IDEMPOTENCY_KEY_REQUIRED")

	_, err = k.Owner.API.WithIdempotencyKey(key).CreateBooking(ctx, k.GarageID, k.request(at(day, 15, 30), true))
	fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "IDEMPOTENCY_KEY_REUSED")
}

// Scenario: E2E-BKG-005 (partial): a manual booking refuses what is not a
// bookable start or a valid job, customer or vehicle; each refusal leaves
// nothing behind, not even the walk-in customer.
func TestManualBookingRefusals(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg005-refusals")
	day := workingDay(0)
	start := at(day, 10, 0)
	api := k.Owner.API

	refused := func(name string, mutate func(*bookingv1.CreateBookingRequest), status int, code string) {
		t.Helper()

		req := k.request(start, false)
		mutate(req)

		_, err := api.WithIdempotencyKey(uuid.NewString()).CreateBooking(ctx, k.GarageID, req)
		fixture.RequireAPIError(t, err, status, code)
		assert.NotEmpty(t, name)
	}

	refused("not on the slot grid", func(r *bookingv1.CreateBookingRequest) { r.StartsAt = timestamppb.New(at(day, 10, 30)) }, http.StatusUnprocessableEntity, "VALIDATION_ERROR")
	refused("in the lunch break", func(r *bookingv1.CreateBookingRequest) { r.StartsAt = timestamppb.New(at(day, 12, 30)) }, http.StatusUnprocessableEntity, "VALIDATION_ERROR")
	refused("in the past", func(r *bookingv1.CreateBookingRequest) { r.StartsAt = timestamppb.New(at(localDay(-1), 10, 0)) }, http.StatusUnprocessableEntity, "VALIDATION_ERROR")
	refused("no start", func(r *bookingv1.CreateBookingRequest) { r.StartsAt = nil }, http.StatusUnprocessableEntity, "VALIDATION_ERROR")
	refused("no job", func(r *bookingv1.CreateBookingRequest) { r.JobIds = nil }, http.StatusUnprocessableEntity, "VALIDATION_ERROR")
	refused("eleven jobs", func(r *bookingv1.CreateBookingRequest) {
		r.JobIds = nil
		for range 11 {
			r.JobIds = append(r.JobIds, uuid.NewString())
		}
	}, http.StatusUnprocessableEntity, "VALIDATION_ERROR")
	refused("a job of nobody", func(r *bookingv1.CreateBookingRequest) { r.JobIds = []string{uuid.NewString()} }, http.StatusUnprocessableEntity, "VALIDATION_ERROR")
	refused("a description too long", func(r *bookingv1.CreateBookingRequest) { r.Description = strings.Repeat("x", 1001) }, http.StatusUnprocessableEntity, "VALIDATION_ERROR")
	refused("a customer of nobody", func(r *bookingv1.CreateBookingRequest) { r.CustomerId, r.VehicleId = uuid.NewString(), "" }, http.StatusNotFound, "")
	refused("a vehicle of nobody", func(r *bookingv1.CreateBookingRequest) { r.VehicleId = uuid.NewString() }, http.StatusNotFound, "")
	refused("nobody at all", func(r *bookingv1.CreateBookingRequest) { r.CustomerId, r.VehicleId = "", "" }, http.StatusUnprocessableEntity, "VALIDATION_ERROR")
	refused("a customer and no vehicle", func(r *bookingv1.CreateBookingRequest) { r.VehicleId = "" }, http.StatusUnprocessableEntity, "VALIDATION_ERROR")

	// Another customer's vehicle.
	other, err := api.CreateCustomer(ctx, k.GarageID, &customerv1.Customer{FullName: "QA Other", PersonalDataConsent: true})
	require.NoError(t, err)

	refused("a vehicle of another customer", func(r *bookingv1.CreateBookingRequest) { r.CustomerId = other.GetId() }, http.StatusUnprocessableEntity, "VALIDATION_ERROR")

	// A deactivated job is refused.
	_, err = api.UpdateJob(ctx, k.GarageID, k.JobID, &cataloguev1.Job{IsActive: false}, "is_active")
	require.NoError(t, err)

	refused("a deactivated job", func(*bookingv1.CreateBookingRequest) {}, http.StatusConflict, "JOB_INACTIVE")

	assert.Zero(t, timeshift.BookingsInDatabase(t, k.GarageID), "none of the refused requests made a booking")
}

// Scenario: E2E-BKG-005 (partial): staff type a contact instead of picking a
// customer: a walk-in customer and their vehicle are created at once. A second
// booking with the same e-mail is refused by the e-mail rule of the garage.
func TestManualBookingWithATypedContactCreatesAWalkInCustomer(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := newKit(t, "bkg005-walkin")
	day := workingDay(0)
	email := fixture.UniqueEmail(t, "walkin")
	api := k.Owner.API

	req := k.request(at(day, 9, 0), false)
	req.CustomerId, req.VehicleId = "", ""
	req.Contact = &bookingv1.BookingContact{Name: "QA Walk-in Lan", Email: "  " + strings.ToUpper(email) + " ", Phone: "0933 000 777"}
	req.VehiclePlate = "29B-130.13"

	booked, err := api.WithIdempotencyKey(uuid.NewString()).CreateBooking(ctx, k.GarageID, req)
	require.NoError(t, err)
	assert.Equal(t, "QA Walk-in Lan", booked.GetContactName())
	assert.Equal(t, email, booked.GetContactEmail(), "the e-mail is stored lower-cased")
	assert.Equal(t, "+84933000777", booked.GetContactPhone(), "the phone in E.164")
	assert.Equal(t, "29B-130.13", booked.GetVehiclePlate())
	assert.Equal(t, "email", booked.GetReminderChannel())
	require.NotEmpty(t, booked.GetCustomerId())

	customer, err := api.GetCustomer(ctx, k.GarageID, booked.GetCustomerId())
	require.NoError(t, err)
	assert.Equal(t, "QA Walk-in Lan", customer.GetFullName())
	assert.Equal(t, email, customer.GetEmail())

	vehicle, err := api.GetVehicle(ctx, k.GarageID, booked.GetVehicleId())
	require.NoError(t, err)
	assert.Equal(t, booked.GetCustomerId(), vehicle.GetCustomerId())

	// The same customer with the plate typed differently finds the same vehicle.
	again := k.request(at(day, 10, 0), false)
	again.VehicleId, again.CustomerId, again.VehiclePlate = "", booked.GetCustomerId(), "29b 13013"

	second, err := api.WithIdempotencyKey(uuid.NewString()).CreateBooking(ctx, k.GarageID, again)
	require.NoError(t, err)
	assert.Equal(t, booked.GetVehicleId(), second.GetVehicleId(), "the plate is matched without separators or case")

	// A typed contact whose e-mail a customer of the garage has is refused, and
	// nothing is left of the request.
	before := timeshift.BookingsInDatabase(t, k.GarageID)

	dup := k.request(at(day, 11, 0), false)
	dup.CustomerId, dup.VehicleId = "", ""
	dup.Contact = &bookingv1.BookingContact{Name: "QA Someone Else", Email: email}
	dup.VehiclePlate = "30A-999.99"

	_, err = api.WithIdempotencyKey(uuid.NewString()).CreateBooking(ctx, k.GarageID, dup)
	fixture.RequireAPIError(t, err, http.StatusConflict, "CUSTOMER_EMAIL_EXISTS")
	assert.Equal(t, before, timeshift.BookingsInDatabase(t, k.GarageID))

	dup.Contact.Email = "not an address"
	_, err = api.WithIdempotencyKey(uuid.NewString()).CreateBooking(ctx, k.GarageID, dup)
	fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "VALIDATION_ERROR")
}
