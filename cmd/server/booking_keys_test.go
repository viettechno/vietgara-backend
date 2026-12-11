package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	bookingDomain "github.com/viettechno/vietgara-backend/internal/booking/domain"
	customerDomain "github.com/viettechno/vietgara-backend/internal/customer/domain"
)

const (
	testSigningKey = "signing-key-signing-key-signing-key!"
	testManageKey  = "manage-key-manage-key-manage-key-!!"
)

func TestBookingKeys(t *testing.T) {
	signing := []byte(testSigningKey)

	t.Run("its own secret signs the links and roots the hashes, whatever the signing key", func(t *testing.T) {
		t.Setenv("BOOKING_MANAGE_KEY", testManageKey)

		manage, root := bookingKeys(signing)
		assert.Equal(t, []byte(testManageKey), manage)
		assert.Equal(t, []byte(testManageKey), root)

		manageRotated, rootRotated := bookingKeys([]byte("another-signing-key-another-signing"))
		assert.Equal(t, manage, manageRotated, "rotating the signing key breaks no link")
		assert.Equal(t, deriveKey(root, "vietgara/booking-contact/v1"), deriveKey(rootRotated, "vietgara/booking-contact/v1"),
			"and resets no counter")
	})

	for name, value := range map[string]string{"unset": "", "too short": "short"} {
		t.Run(name+": it follows the signing key", func(t *testing.T) {
			t.Setenv("BOOKING_MANAGE_KEY", value)

			manage, root := bookingKeys(signing)
			assert.Equal(t, deriveKey(signing, "vietgara/booking-manage/v1"), manage)
			assert.Equal(t, signing, root)
		})
	}

	t.Run("the contact and address keys are apart", func(t *testing.T) {
		t.Setenv("BOOKING_MANAGE_KEY", testManageKey)

		_, root := bookingKeys(signing)
		contact, ip := deriveKey(root, "vietgara/booking-contact/v1"), deriveKey(root, "vietgara/booking-ip/v1")
		assert.NotEqual(t, contact, ip)
		assert.NotEqual(t, []byte(testManageKey), contact)
	})
}

func TestBookingPlateIsTheCustomerModulesPlate(t *testing.T) {
	t.Parallel()

	got, err := bookingPlate("  51f-123.45 ")
	require.NoError(t, err)
	assert.Equal(t, "51F-123.45", got)

	// 15 characters but 21 bytes: the booking used to count characters, the
	// vehicle counts bytes, so verification would have refused what creation took.
	multibyte := "51F12345 ĐĐĐĐĐĐ"

	_, err = customerDomain.NormalizeLicensePlate(multibyte)
	require.ErrorIs(t, err, customerDomain.ErrInvalidLicensePlate)

	_, err = bookingPlate(multibyte)
	assertPlateField(t, err, "invalid")

	_, err = bookingPlate("  ")
	assertPlateField(t, err, "required")

	// Whatever creation accepts, verification accepts as it was stored.
	again, err := customerDomain.NormalizeLicensePlate(got)
	require.NoError(t, err)
	assert.Equal(t, got, again)

	_, err = bookingPlate("5-1")
	assertPlateField(t, err, "invalid")
}

func assertPlateField(t *testing.T, err error, issue string) {
	t.Helper()

	var field *bookingDomain.FieldError

	require.ErrorAs(t, err, &field)
	assert.Equal(t, "vehiclePlate", field.Field)
	assert.Equal(t, issue, field.Issue)
}
