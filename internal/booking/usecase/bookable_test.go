package usecase_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/internal/booking/usecase"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
	"github.com/viettechno/vietgara-backend/pkg/baytype"
)

func jobs() []usecase.JobView {
	return []usecase.JobView{
		{ID: jobID, Name: "Wheel alignment", Category: "Chassis", DurationMinutes: 60, LaborPrice: 150000},
		{ID: "77777777-0000-0000-0000-000000000001", Name: "Oil change", DurationMinutes: 30, LaborPrice: 80000},
	}
}

func TestListBookableJobsShowsThePriceOnlyWhenTheGarageDoes(t *testing.T) {
	t.Parallel()

	for _, shown := range []bool{false, true} {
		uc, d := newUseCase(t)
		s := shop()
		s.ShowReferencePrices = shown
		d.settings(s)
		d.Jobs.EXPECT().Active(mock.Anything, garageID).Return(jobs(), nil)

		got, err := uc.ListBookableJobs(t.Context(), garageID)
		require.NoError(t, err)
		require.Len(t, got, 2)
		assert.Equal(t, "Wheel alignment", got[0].Name)
		assert.Equal(t, 60, got[0].DurationMinutes)

		if shown {
			require.NotNil(t, got[0].LaborPrice)
			assert.EqualValues(t, 150000, *got[0].LaborPrice)
		} else {
			assert.Nil(t, got[0].LaborPrice, "price-free: creating a booking needs no quote.read")
		}
	}

	uc, d := newUseCase(t)
	d.Repo.EXPECT().GetSettings(mock.Anything, garageID).Return(domain.Settings{}, errBoom)

	_, err := uc.ListBookableJobs(t.Context(), garageID)
	requireApp(t, err, apperror.CodeInternal, "")

	uc, d = newUseCase(t)
	d.settings(shop())
	d.Jobs.EXPECT().Active(mock.Anything, garageID).Return(nil, errBoom)

	_, err = uc.ListBookableJobs(t.Context(), garageID)
	requireApp(t, err, apperror.CodeInternal, "")
}

func TestListBookableJobsSaysTheBayTypeOfTheStaffListOnly(t *testing.T) {
	t.Parallel()

	named := []usecase.JobView{
		{ID: jobID, Name: "Brakes", DurationMinutes: 90, BayType: baytype.Lift}, {ID: "77777777-0000-0000-0000-000000000001", Name: "Oil"},
	}

	uc, d := newUseCase(t)
	d.settings(shop())
	d.Jobs.EXPECT().Active(mock.Anything, garageID).Return(named, nil)

	got, err := uc.ListBookableJobs(t.Context(), garageID)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, baytype.Lift, got[0].BayType)
	assert.Equal(t, baytype.None, got[1].BayType)

	public, _, e := newPublic(t)
	e.slugKnown()
	e.pageOpen(openSettings())
	e.Jobs.EXPECT().Active(mock.Anything, garageID).Return(named, nil)

	page, err := public.GetPage(t.Context(), slug)
	require.NoError(t, err)
	require.Len(t, page.Jobs, 2)
	assert.Equal(t, baytype.None, page.Jobs[0].BayType, "the public page does not say it")
}

func TestUpdateSettingsKeepsTheReferencePricesWhenTheFieldIsLeftOut(t *testing.T) {
	t.Parallel()

	req := func(show *bool) usecase.UpdateSettingsRequest {
		return usecase.UpdateSettingsRequest{
			GarageID: garageID, ActorID: actorID, Enabled: new(true), Slug: "qa-gara", WorkingHours: shop().WorkingHours, SlotMinutes: 60,
			CapacityPerSlot: 2, MinLeadMinutes: new(120), MaxAdvanceDays: 30, CancelWindowMinutes: new(120),
			AutoConfirm: new(false), ManualAfterNoShows: new(false), ShowReferencePrices: show,
		}
	}

	for name, tc := range map[string]struct {
		stored bool
		sent   *bool
		want   bool
	}{
		"left out keeps it on":      {stored: true, sent: nil, want: true},
		"left out keeps it off":     {stored: false, sent: nil, want: false},
		"false switches it off":     {stored: true, sent: new(false), want: false},
		"true switches it on":       {stored: false, sent: new(true), want: true},
		"true keeps it on":          {stored: true, sent: new(true), want: true},
		"false keeps it off, again": {stored: false, sent: new(false), want: false},
	} {
		uc, d := newUseCase(t)
		before := shop()
		before.ShowReferencePrices = tc.stored
		d.settings(before)
		d.timezone(zoneName)
		d.audited(usecase.ActionSettingsUpdated)
		d.Repo.EXPECT().SaveSettings(mock.Anything, mock.MatchedBy(func(s domain.Settings) bool { return s.ShowReferencePrices == tc.want })).Return(nil)

		got, _, err := uc.UpdateSettings(t.Context(), req(tc.sent))
		require.NoError(t, err, name)
		assert.Equal(t, tc.want, got.ShowReferencePrices, name)
	}
}

func TestConfirmRefusesWhileTheCustomerIsDeactivated(t *testing.T) {
	t.Parallel()

	uc, d := newUseCase(t)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(domain.StatusRequested), nil)

	inactive := an()
	inactive.Active = false
	d.Customers.EXPECT().Customer(mock.Anything, garageID, customerID).Return(inactive, nil)

	_, err := uc.Confirm(t.Context(), usecase.ConfirmRequest{GarageID: garageID, BookingID: bookingID, ActorID: actorID})
	requireApp(t, err, apperror.CodeFailedPrecondition, usecase.ReasonCustomerInactive)

	uc, d = newUseCase(t)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(domain.StatusRequested), nil)
	d.Customers.EXPECT().Customer(mock.Anything, garageID, customerID).Return(usecase.CustomerView{}, domain.ErrCustomerNotFound)

	_, err = uc.Confirm(t.Context(), usecase.ConfirmRequest{GarageID: garageID, BookingID: bookingID, ActorID: actorID})
	requireApp(t, err, apperror.CodeNotFound, "")

	// A booking with no customer yet has nothing to check.
	uc, d = newUseCase(t)
	noCustomer := stored(domain.StatusRequested)
	noCustomer.CustomerID = nil
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(noCustomer, nil)
	d.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil)
	d.audited(usecase.ActionConfirmed)
	d.afterwards()

	_, err = uc.Confirm(t.Context(), usecase.ConfirmRequest{GarageID: garageID, BookingID: bookingID, ActorID: actorID})
	require.NoError(t, err)
}

func TestChangesPublishTheirEvents(t *testing.T) {
	t.Parallel()

	type payload struct {
		BookingID string `json:"booking_id"`
		GarageID  string `json:"garage_id"`
		Status    string `json:"status"`
		Origin    string `json:"origin"`
	}

	capture := func(d *deps, eventType string) *payload {
		var got payload

		d.Events.ExpectedCalls = nil
		d.Events.EXPECT().Publish(mock.Anything, eventType, garageID, actorID, mock.Anything).
			Run(func(_ context.Context, _, _, _ string, p any) {
				raw, err := json.Marshal(p)
				require.NoError(t, err)
				require.NoError(t, json.Unmarshal(raw, &got))
				assert.NotContains(t, string(raw), "An Nguyen", "no personal data in an event (D30)")
				assert.NotContains(t, string(raw), "reason")
			}).Return(nil).Once()

		return &got
	}

	t.Run("a staff confirmation is booking.confirmed from staff", func(t *testing.T) {
		t.Parallel()

		uc, d := newUseCase(t)
		got := capture(d, usecase.EventConfirmed)
		d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(domain.StatusRequested), nil)
		d.Customers.EXPECT().Customer(mock.Anything, garageID, customerID).Return(an(), nil)
		d.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil)
		d.audited(usecase.ActionConfirmed)
		d.afterwards()

		_, err := uc.Confirm(t.Context(), usecase.ConfirmRequest{GarageID: garageID, BookingID: bookingID, ActorID: actorID})
		require.NoError(t, err)
		assert.Equal(t, payload{BookingID: bookingID, GarageID: garageID, Status: "confirmed", Origin: "staff"}, *got)
	})

	t.Run("a rejection is booking.rejected without its reason", func(t *testing.T) {
		t.Parallel()

		uc, d := newUseCase(t)
		got := capture(d, usecase.EventRejected)
		d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(domain.StatusRequested), nil)
		d.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil)
		d.audited(usecase.ActionRejected)
		d.afterwards()

		_, err := uc.Reject(t.Context(), garageID, bookingID, actorID, "Closed that day")
		require.NoError(t, err)
		assert.Equal(t, "rejected", got.Status)
	})

	t.Run("a failed publish fails the change", func(t *testing.T) {
		t.Parallel()

		uc, d := newUseCase(t)
		d.Events.ExpectedCalls = nil
		d.Events.EXPECT().Publish(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(errBoom)
		d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, true).Return(stored(domain.StatusRequested), nil)
		d.Repo.EXPECT().SaveBooking(mock.Anything, mock.Anything).Return(nil)
		d.audited(usecase.ActionRejected)

		_, err := uc.Reject(t.Context(), garageID, bookingID, actorID, "No")
		requireApp(t, err, apperror.CodeInternal, "")
	})
}

func TestViewsCarryTheFlagsForStaff(t *testing.T) {
	t.Parallel()

	uc, d := newUseCase(t)
	b := stored(domain.StatusRequested)
	b.PhoneConflictCustomerID = new("88888888-8888-8888-8888-888888888888")

	d.Customers.ExpectedCalls = nil
	d.Customers.EXPECT().InactiveIDs(mock.Anything, garageID, []string{customerID}).Return(map[string]bool{customerID: true}, nil)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(b, nil)
	d.settings(shop())
	d.timezone(zoneName)
	d.Photos.ExpectedCalls = nil
	d.Photos.EXPECT().IDs(mock.Anything, garageID, bookingID).Return([]string{"file-1", "file-2"}, nil)

	got, err := uc.Get(t.Context(), garageID, bookingID)
	require.NoError(t, err)
	assert.True(t, got.CustomerDeactivated)
	assert.Equal(t, []string{"file-1", "file-2"}, got.PhotoFileIDs)
	assert.Equal(t, "88888888-8888-8888-8888-888888888888", *got.PhoneConflictCustomerID)

	uc, d = newUseCase(t)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(stored(domain.StatusRequested), nil)
	d.settings(shop())
	d.timezone(zoneName)
	d.Photos.ExpectedCalls = nil
	d.Photos.EXPECT().IDs(mock.Anything, garageID, bookingID).Return(nil, errBoom)

	_, err = uc.Get(t.Context(), garageID, bookingID)
	requireApp(t, err, apperror.CodeInternal, "")
}

func TestNotice(t *testing.T) {
	t.Parallel()

	uc, d := newUseCase(t)
	b := stored(domain.StatusConfirmed)
	b.ContactEmail, b.Locale = new("an@example.test"), "en"

	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(b, nil)
	d.timezone(zoneName)
	d.Jobs.EXPECT().Named(mock.Anything, garageID, []string{jobID}).Return(jobs()[:1], nil)

	n, err := uc.Notice(t.Context(), garageID, bookingID)
	require.NoError(t, err)
	assert.Equal(t, "an@example.test", n.ContactEmail)
	assert.Equal(t, "en", n.Locale)
	assert.Equal(t, []string{"Wheel alignment"}, n.JobNames)
	assert.Equal(t, customerID, n.CustomerID)
	assert.Equal(t, zoneName, n.Timezone)

	id, ok := domain.ParseManageToken(manageKey, n.ManageToken)
	assert.True(t, ok)
	assert.Equal(t, bookingID, id, "the link opens this booking")

	uc, d = newUseCase(t)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(nil, domain.ErrBookingNotFound)

	_, err = uc.Notice(t.Context(), garageID, bookingID)
	requireApp(t, err, apperror.CodeNotFound, "")

	uc, d = newUseCase(t)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(stored(domain.StatusConfirmed), nil)
	d.Garages.EXPECT().Timezone(mock.Anything, garageID).Return("", errBoom)

	_, err = uc.Notice(t.Context(), garageID, bookingID)
	requireApp(t, err, apperror.CodeInternal, "")

	uc, d = newUseCase(t)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(stored(domain.StatusConfirmed), nil)
	d.timezone(zoneName)
	d.Jobs.EXPECT().Named(mock.Anything, garageID, mock.Anything).Return(nil, errBoom)

	_, err = uc.Notice(t.Context(), garageID, bookingID)
	requireApp(t, err, apperror.CodeInternal, "")
}

func TestExists(t *testing.T) {
	t.Parallel()

	uc, d := newUseCase(t)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(stored(domain.StatusConfirmed), nil)

	ok, err := uc.Exists(t.Context(), garageID, bookingID)
	require.NoError(t, err)
	assert.True(t, ok)

	uc, d = newUseCase(t)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(nil, domain.ErrBookingNotFound)

	ok, err = uc.Exists(t.Context(), garageID, bookingID)
	require.NoError(t, err)
	assert.False(t, ok)

	uc, d = newUseCase(t)
	d.Repo.EXPECT().FindBooking(mock.Anything, garageID, bookingID, false).Return(nil, errBoom)

	_, err = uc.Exists(t.Context(), garageID, bookingID)
	require.Error(t, err)
}
