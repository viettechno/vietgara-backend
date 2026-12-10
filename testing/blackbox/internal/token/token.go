// Package token makes the manage token of a booking the way the backend does
// (LLD 12.6): base64url(booking_id || HMAC-SHA-256(key, booking_id)). The suite
// uses it, with the key of the stubbed stack, for what only a forger can do:
// the token of a booking that is not verified yet, or a token with one byte
// changed.
package token

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"

	"github.com/google/uuid"
)

// Manage is the token of the booking.
func Manage(key []byte, bookingID string) (string, error) {
	id, err := uuid.Parse(bookingID)
	if err != nil {
		return "", err
	}

	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(id[:])

	return base64.RawURLEncoding.EncodeToString(mac.Sum(id[:])), nil
}
