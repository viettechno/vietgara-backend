package domain_test

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
)

const bookingUUID = "22222222-2222-2222-2222-222222222222"

var key = []byte("0123456789abcdef0123456789abcdef")

func TestManageTokenRoundTrips(t *testing.T) {
	t.Parallel()

	token, err := domain.ManageToken(key, bookingUUID)
	require.NoError(t, err)
	assert.Len(t, token, 64, "16 bytes of id and 32 of HMAC, base64url without padding")

	id, ok := domain.ParseManageToken(key, token)
	assert.True(t, ok)
	assert.Equal(t, bookingUUID, id)

	_, ok = domain.ParseManageToken(key, " "+token+" ")
	assert.True(t, ok, "the page may pass the fragment with spaces")

	_, err = domain.ManageToken(key, "not-an-id")
	require.Error(t, err)
}

func TestManageTokenRefusesWhatWasNotMadeByTheServer(t *testing.T) {
	t.Parallel()

	token, err := domain.ManageToken(key, bookingUUID)
	require.NoError(t, err)

	raw, err := base64.RawURLEncoding.DecodeString(token)
	require.NoError(t, err)

	other := append([]byte(nil), raw...)
	other[0] ^= 1 // another booking id with the old HMAC

	flipped := append([]byte(nil), raw...)
	flipped[len(flipped)-1] ^= 1 // the HMAC changed

	for name, bad := range map[string]string{
		"empty":         "",
		"not base64":    "!!!",
		"too short":     token[:60],
		"too long":      token + "AA",
		"another id":    base64.RawURLEncoding.EncodeToString(other),
		"another mac":   base64.RawURLEncoding.EncodeToString(flipped),
		"padded":        token + "==",
		"the id alone":  base64.RawURLEncoding.EncodeToString(raw[:16]),
		"wrong the key": strings.Repeat("A", 64),
	} {
		_, ok := domain.ParseManageToken(key, bad)
		assert.False(t, ok, name)
	}

	_, ok := domain.ParseManageToken([]byte("another key another key another!"), token)
	assert.False(t, ok, "a token of another key")
}

func TestOTP(t *testing.T) {
	t.Parallel()

	code := domain.NewOTPCode()
	assert.Regexp(t, `^\d{6}$`, code)

	secret := []byte("secret")
	otp := domain.NewOTP(secret, "b-1", "123456", t0, domain.OTPResendCooldown)

	assert.Equal(t, t0.Add(10*time.Minute), otp.ExpiresAt)
	assert.Equal(t, t0.Add(30*time.Second), otp.ResendAt)
	assert.Equal(t, t0.Add(5*time.Second), domain.NewOTP(secret, "b-1", "123456", t0, 5*time.Second).ResendAt, "the wait is configurable")
	assert.True(t, otp.Matches(secret, "b-1", "123456"))
	assert.False(t, otp.Matches(secret, "b-1", "123457"))
	assert.False(t, otp.Matches(secret, "b-2", "123456"), "bound to the booking")
	assert.False(t, otp.Matches([]byte("other"), "b-1", "123456"), "bound to the server secret")
	assert.NotContains(t, otp.CodeHash, "123456")
	assert.Equal(t, "booking_verification:b-1", domain.OTPKey("b-1"))

	assert.False(t, otp.Expired(t0.Add(9*time.Minute)))
	assert.True(t, otp.Expired(t0.Add(10*time.Minute)))
}

func TestContactHash(t *testing.T) {
	t.Parallel()

	a := domain.ContactHash(key, "an@example.test")
	assert.Len(t, a, 32)
	assert.Equal(t, a, domain.ContactHash(key, "an@example.test"))
	assert.NotEqual(t, a, domain.ContactHash(key, "binh@example.test"))
	assert.NotEqual(t, a, domain.ContactHash([]byte("other key"), "an@example.test"))
}

func TestNormalizePlate(t *testing.T) {
	t.Parallel()

	got, err := domain.NormalizePlate("  51f-123.45 ")
	require.NoError(t, err)
	assert.Equal(t, "51F-123.45", got)

	for name, bad := range map[string]string{
		"empty":     "  ",
		"too short": "5-1",
		"too long":  "51F-123.45678901234",
		"no key":    "---.---",
	} {
		_, err := domain.NormalizePlate(bad)
		require.Error(t, err, name)
	}

	_, err = domain.NormalizePlate("")

	var field *domain.FieldError

	require.ErrorAs(t, err, &field)
	assert.Equal(t, "vehiclePlate", field.Field)
}

func TestNormalizeLocaleAndSlug(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "en", domain.NormalizeLocale(" EN "))
	assert.Equal(t, "vi", domain.NormalizeLocale(""))
	assert.Equal(t, "vi", domain.NormalizeLocale("fr"))

	assert.True(t, domain.ValidSlug("qa-gara-1-1"))
	assert.False(t, domain.ValidSlug("QA"))
	assert.False(t, domain.ValidSlug("a b"))
}

func TestPublicBookingHoldsItsSlotUntilVerified(t *testing.T) {
	t.Parallel()

	b := domain.NewPublicBooking("b-1", "g-1", t0, t0.Add(time.Hour), t0.Add(-time.Hour))
	assert.Equal(t, domain.StatusPendingVerification, b.Status)
	assert.Equal(t, domain.SourcePublic, b.Source)
	assert.Nil(t, b.CustomerID)
	require.NotNil(t, b.HoldExpiresAt)
	assert.Equal(t, t0.Add(-time.Hour+15*time.Minute), *b.HoldExpiresAt)

	assert.True(t, b.HoldLive(t0.Add(-time.Hour+14*time.Minute)))
	assert.False(t, b.HoldLive(t0.Add(-time.Hour+15*time.Minute)))
	assert.False(t, (&domain.Booking{}).HoldLive(t0), "no hold, no slot")
}

func TestVerify(t *testing.T) {
	t.Parallel()

	b := domain.NewPublicBooking("b-1", "g-1", t0, t0.Add(time.Hour), t0.Add(-time.Hour))
	require.NoError(t, b.Verify(false, t0.Add(-50*time.Minute)))
	assert.Equal(t, domain.StatusRequested, b.Status)
	assert.Nil(t, b.HoldExpiresAt, "the hold ends with the verification")
	assert.Nil(t, b.ConfirmedAt)

	require.ErrorIs(t, b.Verify(false, t0), domain.ErrInvalidTransition, "only an unverified booking is verified")

	auto := domain.NewPublicBooking("b-2", "g-1", t0, t0.Add(time.Hour), t0.Add(-time.Hour))
	require.NoError(t, auto.Verify(true, t0.Add(-50*time.Minute)))
	assert.Equal(t, domain.StatusConfirmed, auto.Status)
	require.NotNil(t, auto.ConfirmedAt)
}

func TestReadOnlyAndPhotos(t *testing.T) {
	t.Parallel()

	before, after := t0.Add(-time.Hour), t0.Add(time.Minute)

	for status, want := range map[domain.Status]bool{
		domain.StatusRequested: false, domain.StatusConfirmed: false,
		domain.StatusRejected: true, domain.StatusCancelled: true, domain.StatusNoShow: true, domain.StatusConverted: true,
		domain.StatusArrived: true, domain.StatusPendingVerification: true,
	} {
		b := booking(status)
		assert.Equal(t, want, b.ReadOnlyAt(before), status)
		assert.Equal(t, !want, b.CanAddPhoto(before), status)
	}

	b := booking(domain.StatusConfirmed)
	assert.True(t, b.ReadOnlyAt(after), "read-only once the start has passed")
	assert.True(t, b.ReadOnlyAt(t0), "and at the start")
	assert.False(t, b.CanAddPhoto(after))
}
