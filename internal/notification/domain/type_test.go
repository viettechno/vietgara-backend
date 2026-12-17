package domain_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/viettechno/vietgara-backend/internal/notification/domain"
)

func TestType(t *testing.T) {
	t.Parallel()

	assert.Len(t, domain.AllTypes, 16)

	for _, typ := range domain.AllTypes {
		assert.True(t, typ.Valid(), typ)
	}

	assert.False(t, domain.Type("").Valid())
	assert.False(t, domain.Type("other").Valid())
	assert.False(t, domain.TypeBookingCode.Valid(), "the booking code is logged, never a setting")

	customer := []domain.Type{
		domain.TypeQuoteReady, domain.TypeVehicleReady, domain.TypePaymentReceived, domain.TypeSettlementReceipt, domain.TypePaymentReminder,
		domain.TypeBookingReceived, domain.TypeBookingConfirmed, domain.TypeBookingRejected,
		domain.TypeBookingRescheduled, domain.TypeBookingCancelled, domain.TypeBookingReminder,
	}

	for _, typ := range domain.AllTypes {
		want := domain.AudienceStaff

		for _, c := range customer {
			if typ == c {
				want = domain.AudienceCustomer
			}
		}

		assert.Equal(t, want, typ.Audience(), typ)
	}

	essential := []domain.Type{
		domain.TypeQuoteReady, domain.TypeSettlementReceipt, domain.TypeBookingReceived, domain.TypeBookingConfirmed, domain.TypeBookingRejected,
		domain.TypeBookingRescheduled, domain.TypeBookingCancelled, domain.TypeBookingReminder,
	}

	for _, typ := range domain.AllTypes {
		assert.Equal(t, slices.Contains(essential, typ), typ.Essential(), typ)
	}

	assert.True(t, domain.TypeBookingCode.Essential(), "the code e-mail is essential")
	assert.Equal(t, domain.AudienceCustomer, domain.TypeBookingCode.Audience())
	assert.False(t, domain.TypeBookingNewStaff.Essential())
	assert.False(t, domain.TypeBookingCancelledStaff.Essential())
}

func TestSettingsEnabled(t *testing.T) {
	t.Parallel()

	assert.True(t, domain.Settings{}.Enabled(domain.TypeLowStock), "no settings means everything is on")
	assert.False(t, domain.Settings{Off: map[domain.Type]bool{domain.TypeLowStock: true}}.Enabled(domain.TypeLowStock))
}
