package usecase_test

import (
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/platform/outbox"
)

func TestHandleCustomerAnonymized(t *testing.T) {
	t.Parallel()

	uc, d := newUseCase(t)
	d.Repo.EXPECT().BookingIDsOfCustomer(mock.Anything, garageID, customerID).Return([]string{bookingID}, nil)
	d.Photos.EXPECT().Delete(mock.Anything, garageID, []string{bookingID}).Return(nil)
	d.Repo.EXPECT().AnonymizeCustomer(mock.Anything, garageID, customerID).Return(nil)

	require.NoError(t, uc.HandleCustomerAnonymized(t.Context(), outbox.Event{
		GarageID: garageID, Data: []byte(`{"customer_id":"` + customerID + `","garage_id":"` + garageID + `"}`),
	}), "the photos of the bookings go with the contact data (D43)")

	uc, d = newUseCase(t)
	d.Repo.EXPECT().BookingIDsOfCustomer(mock.Anything, garageID, customerID).Return(nil, nil)
	d.Photos.EXPECT().Delete(mock.Anything, garageID, []string(nil)).Return(nil)
	d.Repo.EXPECT().AnonymizeCustomer(mock.Anything, garageID, customerID).Return(errBoom)
	require.ErrorIs(t, uc.HandleCustomerAnonymized(t.Context(), outbox.Event{
		GarageID: garageID, Data: []byte(`{"customer_id":"` + customerID + `"}`),
	}), errBoom, "a failure is returned, so the event is delivered again")

	uc, d = newUseCase(t)
	d.Repo.EXPECT().BookingIDsOfCustomer(mock.Anything, garageID, customerID).Return(nil, errBoom)
	require.ErrorIs(t, uc.HandleCustomerAnonymized(t.Context(), outbox.Event{
		GarageID: garageID, Data: []byte(`{"customer_id":"` + customerID + `"}`),
	}), errBoom)

	uc, d = newUseCase(t)
	d.Repo.EXPECT().BookingIDsOfCustomer(mock.Anything, garageID, customerID).Return([]string{bookingID}, nil)
	d.Photos.EXPECT().Delete(mock.Anything, garageID, []string{bookingID}).Return(errBoom)
	require.ErrorIs(t, uc.HandleCustomerAnonymized(t.Context(), outbox.Event{
		GarageID: garageID, Data: []byte(`{"customer_id":"` + customerID + `"}`),
	}), errBoom, "the contact data stays until the photos are gone")
}

func TestHandleCustomerAnonymizedDropsAMalformedEvent(t *testing.T) {
	t.Parallel()

	for name, event := range map[string]outbox.Event{
		"not json":    {GarageID: garageID, Data: []byte(`{`)},
		"no customer": {GarageID: garageID, Data: []byte(`{}`)},
		"no garage":   {Data: []byte(`{"customer_id":"` + customerID + `"}`)},
	} {
		uc, _ := newUseCase(t)

		require.NoError(t, uc.HandleCustomerAnonymized(t.Context(), event), name)
	}
}
