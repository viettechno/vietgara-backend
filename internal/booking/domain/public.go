package domain

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"math/big"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// The rules of the public booking flow (Release 14.1, LLD 12.6, D17 to D22).
const (
	// HoldDuration is how long an unverified booking holds its slot.
	HoldDuration = 15 * time.Minute
	// UnverifiedRetention is how long after the hold ended an unverified booking
	// is deleted (D3).
	UnverifiedRetention = time.Hour

	// MaxOpenPerGarage and MaxOpenPlatform bound the verified open bookings of one
	// e-mail (FR-BKG-08).
	MaxOpenPerGarage = 2
	MaxOpenPlatform  = 5

	// MaxPhotos and MaxPhotoBytes bound the photos of one booking (D6).
	MaxPhotos     = 3
	MaxPhotoBytes = 5 << 20

	// ManualAfterNoShowCount is how many no-shows make a contact need manual
	// confirmation when the garage requires it (LLD 12.5).
	ManualAfterNoShowCount = 2
)

// The verification code (D20): six digits, valid for 10 minutes, at most five
// wrong attempts, and a new code after 30 seconds.
const (
	OTPLength         = 6
	OTPTTL            = 10 * time.Minute
	OTPResendCooldown = 30 * time.Second
	OTPMaxAttempts    = 5

	otpPurpose = "booking_verification"
)

// The caps against e-mail bombing: a booking has at most 4 codes (the first and 3
// resends), and an address at most 6 codes in a rolling hour across every garage.
const (
	MaxCodesPerBooking = 4
	MaxCodesPerContact = 6
	ContactCodesWindow = time.Hour
	BookingCodesWindow = 2 * time.Hour
)

// OTP is an issued verification code. Only a hash of the code is kept.
type OTP struct {
	CodeHash  string
	ExpiresAt time.Time
	ResendAt  time.Time
	Attempts  int
}

// OTPKey identifies the code of one booking and purpose.
func OTPKey(bookingID string) string { return otpPurpose + ":" + bookingID }

// NewOTPCode returns a random six-digit code.
func NewOTPCode() string {
	n, _ := rand.Int(rand.Reader, big.NewInt(1_000_000)) // crypto/rand never fails (Go 1.24+)

	s := n.String()
	for len(s) < OTPLength {
		s = "0" + s
	}

	return s
}

// HashOTP is the HMAC of code, bound to the booking and the purpose, under the
// server secret: a stored hash is useless for any other booking, and a six-digit
// code cannot be recovered from it by trying every value without the secret.
func HashOTP(secret []byte, bookingID, code string) string {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte("otp|" + OTPKey(bookingID) + "|" + code))

	return hex.EncodeToString(mac.Sum(nil))
}

// NewOTP issues code at now; a new code can be asked for after resendAfter.
func NewOTP(secret []byte, bookingID, code string, now time.Time, resendAfter time.Duration) *OTP {
	return &OTP{CodeHash: HashOTP(secret, bookingID, code), ExpiresAt: now.Add(OTPTTL), ResendAt: now.Add(resendAfter)}
}

// Matches compares code in constant time.
func (o *OTP) Matches(secret []byte, bookingID, code string) bool {
	return subtle.ConstantTimeCompare([]byte(o.CodeHash), []byte(HashOTP(secret, bookingID, code))) == 1
}

// Expired reports whether the code can no longer be used at now.
func (o *OTP) Expired(now time.Time) bool { return !now.Before(o.ExpiresAt) }

// ManageToken is base64url(booking_id || HMAC-SHA-256(key, booking_id)): the
// 16-byte booking id followed by the 32-byte HMAC, 64 characters. Nothing is
// stored; the link in every e-mail carries it (LLD 12.6, D5).
func ManageToken(key []byte, bookingID string) (string, error) {
	id, err := uuid.Parse(bookingID)
	if err != nil {
		return "", err
	}

	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(id[:])

	return base64.RawURLEncoding.EncodeToString(mac.Sum(id[:])), nil
}

// ParseManageToken returns the booking id of a manage token, comparing its HMAC
// with the recomputed one in constant time; ok is false for any other token.
func ParseManageToken(key []byte, token string) (string, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(token))
	if err != nil || len(raw) != 16+sha256.Size {
		return "", false
	}

	id := raw[:16]

	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(id)

	if !hmac.Equal(mac.Sum(nil), raw[16:]) {
		return "", false
	}

	parsed, err := uuid.FromBytes(id)
	if err != nil {
		return "", false
	}

	return parsed.String(), true
}

// ContactHash is the HMAC of the normalized e-mail: the key of the per-contact
// limits and the no-show count, which stores no readable address (LLD 12.2).
func ContactHash(key []byte, normalizedEmail string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("contact|" + normalizedEmail))

	return mac.Sum(nil)
}

// Bounds of a plate, as the vehicles table keeps them: 4 to 12 letters or digits,
// at most 20 characters.
const (
	minPlateKeyLength = 4
	maxPlateKeyLength = 12
)

// NormalizePlate upper-cases a plate and collapses inner whitespace, keeping
// separators such as "-" and "." for display, like vehicles.license_plate.
func NormalizePlate(plate string) (string, error) {
	p := strings.ToUpper(strings.Join(strings.Fields(plate), " "))
	if p == "" {
		return "", required("vehiclePlate", "vehiclePlate is required")
	}

	key := 0

	for _, r := range p {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			key++
		}
	}

	if key < minPlateKeyLength || key > maxPlateKeyLength || utf8.RuneCountInString(p) > MaxVehiclePlateLength {
		return "", invalid("vehiclePlate", "vehiclePlate is 4 to 12 letters or digits")
	}

	return p, nil
}

// NormalizeLocale returns "en" or the default "vi".
func NormalizeLocale(v string) string {
	if strings.EqualFold(strings.TrimSpace(v), "en") {
		return "en"
	}

	return defaultLocale
}

// NewPublicBooking returns a booking a customer just submitted on the public
// page: it holds its slot until the hold ends and has no customer yet.
func NewPublicBooking(id, garageID string, start, end, now time.Time) *Booking {
	hold := now.Add(HoldDuration)

	return &Booking{
		ID: id, GarageID: garageID, Status: StatusPendingVerification, Source: SourcePublic, StartsAt: start, EndsAt: end,
		HoldExpiresAt: &hold, Locale: defaultLocale, CreatedAt: now, UpdatedAt: now,
	}
}

// HoldLive reports whether an unverified booking still holds its slot at now.
func (b *Booking) HoldLive(now time.Time) bool {
	return b.HoldExpiresAt != nil && b.HoldExpiresAt.After(now)
}

// Verify makes an unverified booking real: confirmed when confirm, else
// requested. The hold ends with it.
func (b *Booking) Verify(confirm bool, now time.Time) error {
	if b.Status != StatusPendingVerification {
		return b.transitionError("verify")
	}

	b.HoldExpiresAt = nil
	b.Status = StatusRequested

	if confirm {
		b.Status, b.ConfirmedAt = StatusConfirmed, &now
	}

	return nil
}

// ReadOnlyAt reports whether the manage page shows the booking and nothing more
// at now: the booking is terminal or arrived, or its start has passed (LLD 12.6).
func (b *Booking) ReadOnlyAt(now time.Time) bool {
	open := b.Status == StatusRequested || b.Status == StatusConfirmed

	return !open || !now.Before(b.StartsAt)
}

// CanAddPhoto reports whether a customer may add a photo now: the booking is
// requested or confirmed and has not started (D6).
func (b *Booking) CanAddPhoto(now time.Time) bool { return !b.ReadOnlyAt(now) }

// CustomerFlag is what staff are told about the customer a public booking was
// matched to (LLD 12.6, D7).
type CustomerFlag struct {
	// PhoneOwnerID is the customer that owns the typed phone, which was not
	// attached to the booking's customer.
	PhoneOwnerID string
	// Deactivated is set when the matched customer is deactivated: the booking is
	// linked to it and stays requested.
	Deactivated bool
}
