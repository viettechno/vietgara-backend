package usecase_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/internal/booking/usecase"
	"github.com/viettechno/vietgara-backend/internal/platform/access"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

const (
	quoteID = "88888888-8888-8888-8888-888888888888"
	orderID = "99999999-9999-9999-9999-999999999999"
)

// payload is an event's payload as the outbox stores it, JSON.
func payload(t *testing.T, v any) map[string]any {
	t.Helper()

	raw, err := json.Marshal(v)
	require.NoError(t, err)

	var out map[string]any

	require.NoError(t, json.Unmarshal(raw, &out))

	return out
}

// published expects the event of the booking, and captures its payload.
func (d *deps) published(t *testing.T, eventType, userID string) *map[string]any {
	t.Helper()

	var got map[string]any

	d.Events.EXPECT().Publish(mock.Anything, eventType, garageID, userID, mock.Anything).
		RunAndReturn(func(_ context.Context, _, _, _ string, p any) error {
			got = payload(t, p)

			return nil
		}).Once()

	return &got
}

// caller is a request of staff holding the permissions.
func caller(t *testing.T, permissions ...access.Permission) context.Context {
	t.Helper()

	return access.WithAccess(t.Context(), &access.Access{GarageID: garageID, UserID: actorID, Active: true, Permissions: permissions})
}

func TestStaffCancelPublishesTheActor(t *testing.T) {
	t.Parallel()

	uc, d := newUseCaseStrictEvents(t)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(domain.StatusConfirmed), nil)
	d.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil)
	d.audited(usecase.ActionCancelled)
	d.afterwards()

	event := d.published(t, usecase.EventCancelled, actorID)

	_, err := uc.Cancel(t.Context(), garageID, bookingID, actorID, "Workshop closed")
	require.NoError(t, err)

	assert.Equal(t, map[string]any{
		"booking_id": bookingID, "garage_id": garageID, "status": "cancelled", "cancelled_by": "staff",
	}, *event, "the reason is free text and stays out of the event (D30)")
}

func TestMarkNoShowPublishesAndKeysTheBookingToItsContact(t *testing.T) {
	t.Parallel()

	past := stored(domain.StatusConfirmed)
	past.StartsAt, past.EndsAt = now.Add(-2*time.Hour), now.Add(-time.Hour)
	past.ContactEmail = new(" An@Example.TEST ")

	uc, d := newUseCaseStrictEvents(t)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(past, nil)
	d.Repo.EXPECT().SaveBooking(mock.Anything, mock.MatchedBy(func(b *domain.Booking) bool {
		return b.Status == domain.StatusNoShow && string(b.ContactHash) == string(domain.ContactHash(contactKey, "an@example.test"))
	})).Return(nil)
	d.audited(usecase.ActionNoShow)
	d.afterwards()

	event := d.published(t, usecase.EventNoShow, actorID)

	_, err := uc.MarkNoShow(t.Context(), garageID, bookingID, actorID)
	require.NoError(t, err)

	assert.Equal(t, "no_show", (*event)["status"])
	assert.Equal(t, bookingID, (*event)["booking_id"])
	assert.NotContains(t, *event, "contact_email", "no personal data in the event")
}

func TestMarkNoShowKeepsTheHashOfAPublicBookingAndSkipsAContactWithNoAddress(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		email *string
		hash  []byte
		want  []byte
	}{
		"a public booking keeps its hash":  {new("an@example.test"), []byte("kept"), []byte("kept")},
		"no address, no hash":              {nil, nil, nil},
		"an address that cannot be hashed": {new("not an address"), nil, nil},
	} {
		past := stored(domain.StatusConfirmed)
		past.StartsAt, past.EndsAt = now.Add(-2*time.Hour), now.Add(-time.Hour)
		past.ContactEmail, past.ContactHash = tc.email, tc.hash

		uc, d := newUseCase(t)
		d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(past, nil)
		d.Repo.EXPECT().SaveBooking(mock.Anything, mock.MatchedBy(func(b *domain.Booking) bool { return string(b.ContactHash) == string(tc.want) })).Return(nil)
		d.audited(usecase.ActionNoShow)
		d.afterwards()

		_, err := uc.MarkNoShow(t.Context(), garageID, bookingID, actorID)
		require.NoError(t, err, name)
	}
}

func TestStaffReschedulePublishesTheMove(t *testing.T) {
	t.Parallel()

	uc, d := newUseCaseStrictEvents(t)
	d.timezone(zoneName)
	d.settings(shop())
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(stored(domain.StatusConfirmed), nil)
	d.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(domain.StatusConfirmed), nil)
	d.Repo.EXPECT().BlockedOverlapping(mock.Anything, garageID, mock.Anything, mock.Anything).Return(nil, nil)
	d.Repo.EXPECT().HeldIntervals(mock.Anything, garageID, mock.Anything, mock.Anything, is(now), bookingID).Return(nil, nil)
	d.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil)
	d.audited(usecase.ActionRescheduled)
	d.afterwards()

	event := d.published(t, usecase.EventRescheduled, actorID)

	req := rescheduleRequest()
	req.StartsAt = at(2, 14, 30)

	_, err := uc.Reschedule(t.Context(), req)
	require.NoError(t, err)

	assert.Equal(t, map[string]any{
		"booking_id": bookingID, "garage_id": garageID, "status": "confirmed", "changed_by": "staff",
		"bay_changed": false, "technician_changed": false, "previous_starts_at": at(1, 10, 0).UTC().Format(time.RFC3339), "starts_at": at(2, 14, 30).UTC().Format(time.RFC3339),
		"ends_at": at(2, 15, 30).UTC().Format(time.RFC3339),
	}, *event)
}

// A move to the start the booking has changes nothing: no slot check, no save, no
// event, and the reminder is neither cleared nor decided again.
func TestStaffRescheduleToTheSameStartChangesNothing(t *testing.T) {
	t.Parallel()

	reminded := now.Add(-time.Hour)
	b := stored(domain.StatusConfirmed)
	b.ReminderSentAt = &reminded

	uc, d := newUseCaseStrictEvents(t)
	d.timezone(zoneName)
	d.settings(shop())
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(stored(domain.StatusConfirmed), nil)
	d.Repo.EXPECT().LockDay(mock.Anything, garageID, mock.Anything).Return(nil)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(b, nil)
	d.afterwards()

	req := rescheduleRequest()
	req.StartsAt = at(1, 10, 0)

	got, err := uc.Reschedule(t.Context(), req)
	require.NoError(t, err)
	assert.Equal(t, &reminded, got.ReminderSentAt)
	assert.Nil(t, got.RescheduledAt)
}

// converting expects what a conversion reads and writes, for a confirmed booking.
func (d *deps) converting(b *domain.Booking, target string) {
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(b, nil)
	d.Customers.EXPECT().Customer(mock.Anything, garageID, customerID).Return(an(), nil)
}

func TestConvertCreatesTheDocumentAndLinksTheBooking(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		from       domain.Status
		target     string
		permission access.Permission
		document   string
		arrives    bool
	}{
		"a confirmed booking to a quote":       {domain.StatusConfirmed, domain.DocumentQuote, access.QuoteWrite, quoteID, true},
		"an arrived booking to a repair order": {domain.StatusArrived, domain.DocumentRepairOrder, access.RepairOrderWrite, orderID, false},
	} {
		b := stored(tc.from)
		b.Description = " Pulls to the left "

		uc, d := newUseCaseStrictEvents(t)
		d.converting(b, tc.target)
		d.Customers.EXPECT().Vehicle(mock.Anything, garageID, vehicleID).Return(vios(), nil)
		d.Documents.EXPECT().Create(mock.Anything, usecase.DocumentRequest{
			GarageID: garageID, ActorID: actorID, Type: tc.target, CustomerID: customerID, VehicleID: vehicleID,
			JobIDs: []string{jobID}, Note: "Pulls to the left",
		}).Return(tc.document, nil)
		d.Repo.EXPECT().SaveBooking(mock.Anything, mock.MatchedBy(func(b *domain.Booking) bool {
			return b.Status == domain.StatusConverted && *b.ConvertedToType == tc.target && *b.ConvertedToID == tc.document &&
				(b.ArrivedAt != nil) == tc.arrives
		})).Return(nil)
		d.audited(usecase.ActionConverted)
		d.afterwards()
		d.Visits.EXPECT().Visits(mock.Anything, garageID, []usecase.DocumentRef{{Type: tc.target, ID: tc.document}}).
			Return(map[usecase.DocumentRef]usecase.Visit{
				{Type: tc.target, ID: tc.document}: {Document: usecase.DocumentRef{Type: tc.target, ID: tc.document}, Status: "waiting"},
			}, nil)

		event := d.published(t, usecase.EventConverted, actorID)

		got, err := uc.Convert(caller(t, tc.permission), usecase.ConvertRequest{
			GarageID: garageID, BookingID: bookingID, ActorID: actorID, Target: tc.target,
		})
		require.NoError(t, err, name)
		assert.Equal(t, domain.StatusConverted, got.Status, name)
		require.NotNil(t, got.Visit, name)
		assert.Equal(t, "waiting", got.Visit.Status, name)

		assert.Equal(t, map[string]any{
			"booking_id": bookingID, "garage_id": garageID, "status": "converted",
			"converted_to_type": tc.target, "converted_to_id": tc.document,
		}, *event, name)

		if tc.arrives {
			require.NotNil(t, got.ArrivedAt, "%s: converting from confirmed sets arrived_at (D8)", name)
			assert.True(t, got.ArrivedAt.Equal(now), name)
		}
	}
}

func TestConvertCarriesTheTechnicianOnlyWhileTheyAreStaff(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		active  bool
		lookup  error
		want    string
		wantErr bool
	}{
		"still staff":       {active: true, want: techID},
		"left the staff":    {active: false, want: ""},
		"the lookup failed": {lookup: errBoom, wantErr: true},
	} {
		b := stored(domain.StatusArrived)
		b.TechnicianID = new(techID)

		uc, d := newUseCaseStrictEvents(t)
		d.converting(b, domain.DocumentRepairOrder)
		d.Staff.EXPECT().Active(mock.Anything, garageID, techID).Return(tc.active, tc.lookup)
		d.Customers.EXPECT().Vehicle(mock.Anything, garageID, vehicleID).Return(vios(), nil)

		if tc.wantErr {
			_, err := uc.Convert(caller(t, access.RepairOrderWrite), usecase.ConvertRequest{
				GarageID: garageID, BookingID: bookingID, ActorID: actorID, Target: domain.DocumentRepairOrder,
			})
			requireApp(t, err, apperror.CodeInternal, "")

			continue
		}

		d.Documents.EXPECT().Create(mock.Anything, mock.MatchedBy(func(r usecase.DocumentRequest) bool {
			return r.TechnicianID == tc.want
		})).Return(orderID, nil)
		d.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil)
		d.audited(usecase.ActionConverted)
		d.afterwards()
		d.Visits.EXPECT().Visits(mock.Anything, garageID, mock.Anything).Return(nil, nil)
		d.published(t, usecase.EventConverted, actorID)

		_, err := uc.Convert(caller(t, access.RepairOrderWrite), usecase.ConvertRequest{
			GarageID: garageID, BookingID: bookingID, ActorID: actorID, Target: domain.DocumentRepairOrder,
		})
		require.NoError(t, err, name)
	}
}

func TestConvertChecksThePermissionOfTheTarget(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		ctx    context.Context
		target string
	}{
		"a quote needs quote.write":               {caller(t, access.BookingWrite, access.RepairOrderWrite), domain.DocumentQuote},
		"a repair order needs repair_order.write": {caller(t, access.BookingWrite, access.QuoteWrite), domain.DocumentRepairOrder},
		"a request with no access is refused":     {t.Context(), domain.DocumentQuote},
	} {
		uc, _ := newUseCase(t)

		_, err := uc.Convert(tc.ctx, usecase.ConvertRequest{GarageID: garageID, BookingID: bookingID, ActorID: actorID, Target: tc.target})
		requireApp(t, err, apperror.CodePermissionDenied, "")
		require.Error(t, err, name)
	}

	// The owner holds every permission.
	owner := access.WithAccess(t.Context(), &access.Access{GarageID: garageID, UserID: actorID, Owner: true, Active: true})
	uc, d := newUseCase(t)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(domain.StatusRequested), nil)

	_, err := uc.Convert(owner, usecase.ConvertRequest{GarageID: garageID, BookingID: bookingID, ActorID: actorID, Target: domain.DocumentQuote})
	requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonInvalidTransition)
}

func TestConvertRefusals(t *testing.T) {
	t.Parallel()

	convert := func(uc *usecase.UseCase) error {
		_, err := uc.Convert(caller(t, access.QuoteWrite), usecase.ConvertRequest{
			GarageID: garageID, BookingID: bookingID, ActorID: actorID, Target: domain.DocumentQuote,
		})

		return err
	}

	t.Run("an unknown target", func(t *testing.T) {
		t.Parallel()

		uc, _ := newUseCase(t)
		_, err := uc.Convert(caller(t, access.QuoteWrite), usecase.ConvertRequest{GarageID: garageID, BookingID: bookingID, Target: ""})
		requireField(t, err, "target")
	})

	t.Run("a second conversion is BOOKING_ALREADY_CONVERTED", func(t *testing.T) {
		t.Parallel()

		uc, d := newUseCase(t)
		d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(domain.StatusConverted), nil)

		requireApp(t, convert(uc), apperror.CodeFailedPrecondition, usecase.ReasonAlreadyConverted)
	})

	t.Run("a status that cannot convert", func(t *testing.T) {
		t.Parallel()

		for _, s := range []domain.Status{domain.StatusRequested, domain.StatusCancelled, domain.StatusNoShow, domain.StatusRejected} {
			uc, d := newUseCase(t)
			d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(s), nil)

			requireApp(t, convert(uc), apperror.CodeFailedPrecondition, usecase.ReasonInvalidTransition)
		}
	})

	t.Run("a booking with no customer", func(t *testing.T) {
		t.Parallel()

		b := stored(domain.StatusConfirmed)
		b.CustomerID = nil

		uc, d := newUseCase(t)
		d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(b, nil)

		requireApp(t, convert(uc), apperror.CodeNotFound, "")
	})

	t.Run("a deactivated customer is reactivated first", func(t *testing.T) {
		t.Parallel()

		inactive := an()
		inactive.Active = false

		uc, d := newUseCase(t)
		d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(domain.StatusConfirmed), nil)
		d.Customers.EXPECT().Customer(mock.Anything, garageID, customerID).Return(inactive, nil)

		requireApp(t, convert(uc), apperror.CodeFailedPrecondition, usecase.ReasonCustomerInactive)
	})

	t.Run("a deactivated vehicle", func(t *testing.T) {
		t.Parallel()

		gone := vios()
		gone.Active = false

		uc, d := newUseCase(t)
		d.converting(stored(domain.StatusConfirmed), domain.DocumentQuote)
		d.Customers.EXPECT().Vehicle(mock.Anything, garageID, vehicleID).Return(gone, nil)

		requireApp(t, convert(uc), apperror.CodeFailedPrecondition, usecase.ReasonVehicleInactive)
	})

	t.Run("a refused document leaves the booking unchanged", func(t *testing.T) {
		t.Parallel()

		limit := apperror.New(apperror.CodeResourceExhausted, "the daily limit is reached").WithReason("PLAN_LIMIT_REACHED")

		uc, d := newUseCase(t)
		d.converting(stored(domain.StatusArrived), domain.DocumentQuote)
		d.Customers.EXPECT().Vehicle(mock.Anything, garageID, vehicleID).Return(vios(), nil)
		d.Documents.EXPECT().Create(mock.Anything, mock.Anything).Return("", limit)

		// No SaveBooking, no audit entry and no event: the mocks would fail the test.
		requireApp(t, convert(uc), apperror.CodeResourceExhausted, "PLAN_LIMIT_REACHED")
	})

	t.Run("a booking that cannot be read", func(t *testing.T) {
		t.Parallel()

		uc, d := newUseCase(t)
		d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(nil, domain.ErrBookingNotFound)

		requireApp(t, convert(uc), apperror.CodeNotFound, "")
	})
}

func TestConvertTakesTheVehicleOfThePlateWhenTheBookingHasNone(t *testing.T) {
	t.Parallel()

	plateOnly := func() *domain.Booking {
		b := stored(domain.StatusConfirmed)
		b.VehicleID = nil

		return b
	}

	uc, d := newUseCaseStrictEvents(t)
	d.converting(plateOnly(), domain.DocumentQuote)
	d.Customers.EXPECT().VehicleByPlate(mock.Anything, garageID, actorID, customerID, "51A-111.11").Return(vios(), nil)
	d.Documents.EXPECT().Create(mock.Anything, mock.MatchedBy(func(r usecase.DocumentRequest) bool { return r.VehicleID == vehicleID })).Return(quoteID, nil)
	d.Repo.EXPECT().SaveBooking(mock.Anything, mock.MatchedBy(func(b *domain.Booking) bool { return b.VehicleID != nil && *b.VehicleID == vehicleID })).Return(nil)
	d.audited(usecase.ActionConverted)
	d.afterwards()
	d.Visits.EXPECT().Visits(mock.Anything, garageID, mock.Anything).Return(nil, nil)
	d.published(t, usecase.EventConverted, actorID)

	got, err := uc.Convert(caller(t, access.QuoteWrite), usecase.ConvertRequest{
		GarageID: garageID, BookingID: bookingID, ActorID: actorID, Target: domain.DocumentQuote,
	})
	require.NoError(t, err)
	assert.Nil(t, got.Visit, "a document that cannot be read has no visit")

	// A plate that belongs to another customer is the customer module's refusal.
	uc, d = newUseCase(t)
	d.converting(plateOnly(), domain.DocumentQuote)
	d.Customers.EXPECT().VehicleByPlate(mock.Anything, garageID, actorID, customerID, "51A-111.11").
		Return(usecase.VehicleView{}, apperror.New(apperror.CodeAlreadyExists, "plate taken"))

	_, err = uc.Convert(caller(t, access.QuoteWrite), usecase.ConvertRequest{
		GarageID: garageID, BookingID: bookingID, ActorID: actorID, Target: domain.DocumentQuote,
	})
	requireApp(t, err, apperror.CodeAlreadyExists, "")
}

func TestByDocument(t *testing.T) {
	t.Parallel()

	converted := stored(domain.StatusConverted)
	converted.ConvertedToType, converted.ConvertedToID = new(domain.DocumentQuote), new(quoteID)

	t.Run("a document the booking was converted to", func(t *testing.T) {
		t.Parallel()

		uc, d := newUseCase(t)
		d.Repo.EXPECT().FindBookingByDocument(mock.Anything, garageID, domain.DocumentQuote, quoteID).Return(converted, nil)
		d.afterwards()
		d.Visits.EXPECT().Visits(mock.Anything, garageID, mock.Anything).Return(nil, nil)

		got, err := uc.ByDocument(t.Context(), garageID, domain.DocumentQuote, quoteID)
		require.NoError(t, err)
		assert.Equal(t, bookingID, got.ID)
	})

	t.Run("a repair order made from the quote of a booking", func(t *testing.T) {
		t.Parallel()

		uc, d := newUseCase(t)
		d.Repo.EXPECT().FindBookingByDocument(mock.Anything, garageID, domain.DocumentRepairOrder, orderID).Return(nil, domain.ErrBookingNotFound)
		d.Visits.EXPECT().SourceQuote(mock.Anything, garageID, orderID).Return(quoteID, nil)
		d.Repo.EXPECT().FindBookingByDocument(mock.Anything, garageID, domain.DocumentQuote, quoteID).Return(converted, nil)
		d.afterwards()
		d.Visits.EXPECT().Visits(mock.Anything, garageID, mock.Anything).Return(nil, nil)

		got, err := uc.ByDocument(t.Context(), garageID, domain.DocumentRepairOrder, orderID)
		require.NoError(t, err)
		assert.Equal(t, bookingID, got.ID)
	})

	t.Run("a repair order made from no quote", func(t *testing.T) {
		t.Parallel()

		uc, d := newUseCase(t)
		d.Repo.EXPECT().FindBookingByDocument(mock.Anything, garageID, domain.DocumentRepairOrder, orderID).Return(nil, domain.ErrBookingNotFound)
		d.Visits.EXPECT().Visits(mock.Anything, mock.Anything, mock.Anything).Return(nil, nil).Maybe()
		d.Visits.EXPECT().SourceQuote(mock.Anything, garageID, orderID).Return("", nil)

		_, err := uc.ByDocument(t.Context(), garageID, domain.DocumentRepairOrder, orderID)
		requireApp(t, err, apperror.CodeNotFound, "")
	})

	t.Run("a quote that no booking made", func(t *testing.T) {
		t.Parallel()

		uc, d := newUseCase(t)
		d.Repo.EXPECT().FindBookingByDocument(mock.Anything, garageID, domain.DocumentQuote, quoteID).Return(nil, domain.ErrBookingNotFound)

		_, err := uc.ByDocument(t.Context(), garageID, domain.DocumentQuote, quoteID)
		requireApp(t, err, apperror.CodeNotFound, "")
	})

	t.Run("an unknown type", func(t *testing.T) {
		t.Parallel()

		uc, _ := newUseCase(t)

		_, err := uc.ByDocument(t.Context(), garageID, "", quoteID)
		requireField(t, err, "type")
	})

	t.Run("an id that is no id", func(t *testing.T) {
		t.Parallel()

		uc, _ := newUseCase(t)

		_, err := uc.ByDocument(t.Context(), garageID, domain.DocumentQuote, "abc")
		requireField(t, err, "id")
	})

	t.Run("the source quote cannot be read", func(t *testing.T) {
		t.Parallel()

		uc, d := newUseCase(t)
		d.Repo.EXPECT().FindBookingByDocument(mock.Anything, garageID, domain.DocumentRepairOrder, orderID).Return(nil, domain.ErrBookingNotFound)
		d.Visits.EXPECT().SourceQuote(mock.Anything, garageID, orderID).Return("", errBoom)

		_, err := uc.ByDocument(t.Context(), garageID, domain.DocumentRepairOrder, orderID)
		requireApp(t, err, apperror.CodeInternal, "")
	})
}

func TestTheCalendarCarriesTheVisitOfConvertedBookings(t *testing.T) {
	t.Parallel()

	quoted, plain := stored(domain.StatusConverted), stored(domain.StatusConfirmed)
	quoted.ConvertedToType, quoted.ConvertedToID = new(domain.DocumentQuote), new(quoteID)

	uc, d := newUseCase(t)
	d.timezone(zoneName)
	d.settings(shop())
	d.Repo.EXPECT().ListBookings(mock.Anything, garageID, mock.Anything, mock.Anything, domain.Status("")).Return([]*domain.Booking{quoted, plain}, nil)

	// One batch for the whole list, with only the converted bookings in it. The
	// quote has become a repair order: its progress is the order's.
	d.Visits.EXPECT().Visits(mock.Anything, garageID, []usecase.DocumentRef{{Type: domain.DocumentQuote, ID: quoteID}}).Return(
		map[usecase.DocumentRef]usecase.Visit{
			{Type: domain.DocumentQuote, ID: quoteID}: {Document: usecase.DocumentRef{Type: domain.DocumentRepairOrder, ID: orderID}, Status: "in_service"},
		}, nil)

	res, err := uc.List(t.Context(), garageID, "2026-12-03", "2026-12-04", "")
	require.NoError(t, err)
	require.Len(t, res.Bookings, 2)
	require.NotNil(t, res.Bookings[0].Visit)
	assert.Equal(t, usecase.Visit{Document: usecase.DocumentRef{Type: domain.DocumentRepairOrder, ID: orderID}, Status: "in_service"}, *res.Bookings[0].Visit)
	assert.Nil(t, res.Bookings[1].Visit, "an unconverted booking has no visit")

	// A list with nothing converted asks for no visits.
	uc, d = newUseCase(t)
	d.timezone(zoneName)
	d.settings(shop())
	d.Repo.EXPECT().ListBookings(mock.Anything, garageID, mock.Anything, mock.Anything, domain.Status("")).Return([]*domain.Booking{plain}, nil)

	_, err = uc.List(t.Context(), garageID, "2026-12-03", "2026-12-04", "")
	require.NoError(t, err)

	// The visit cannot be read.
	uc, d = newUseCase(t)
	d.timezone(zoneName)
	d.settings(shop())
	d.Repo.EXPECT().ListBookings(mock.Anything, garageID, mock.Anything, mock.Anything, domain.Status("")).Return([]*domain.Booking{quoted}, nil)
	d.Visits.EXPECT().Visits(mock.Anything, garageID, mock.Anything).Return(nil, errBoom)

	_, err = uc.List(t.Context(), garageID, "2026-12-03", "2026-12-04", "")
	requireApp(t, err, apperror.CodeInternal, "")
}
