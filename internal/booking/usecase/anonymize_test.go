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
	d.Repo.EXPECT().AnonymizeCustomer(mock.Anything, garageID, customerID).Return(nil)

	require.NoError(t, uc.HandleCustomerAnonymized(t.Context(), outbox.Event{
		GarageID: garageID, Data: []byte(`{"customer_id":"` + customerID + `","garage_id":"` + garageID + `"}`),
	}))

	uc, d = newUseCase(t)
	d.Repo.EXPECT().AnonymizeCustomer(mock.Anything, garageID, customerID).Return(errBoom)
	require.ErrorIs(t, uc.HandleCustomerAnonymized(t.Context(), outbox.Event{
		GarageID: garageID, Data: []byte(`{"customer_id":"` + customerID + `"}`),
	}), errBoom, "a failure is returned, so the event is delivered again")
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
