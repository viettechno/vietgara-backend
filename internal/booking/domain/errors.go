package domain

import (
	"errors"
	"fmt"
)

// Errors of the Booking module. The use case maps them to API errors.
var (
	ErrSettingsIncomplete = errors.New("enabled, minLeadMinutes, cancelWindowMinutes, autoConfirm and manualAfterNoShows are required")
	ErrSlugTaken          = errors.New("another garage already uses this booking page address")
	ErrBlockedNotFound    = errors.New("blocked period not found")
	ErrBookingNotFound    = errors.New("booking not found")
	ErrSlotFull           = errors.New("this slot is full")
	ErrInvalidTransition  = errors.New("the booking's status does not allow this action")
	ErrCustomerNotFound   = errors.New("customer not found")
	ErrVehicleNotFound    = errors.New("vehicle not found")
	ErrCustomerInactive   = errors.New("the customer is deactivated")
	ErrVehicleInactive    = errors.New("the vehicle is deactivated")
	ErrJobNotFound        = errors.New("job not found")
	ErrJobInactive        = errors.New("job is deactivated")

	// The public flow (Release 14.1).
	ErrPageNotFound     = errors.New("this booking page is not available")
	ErrHoldExpired      = errors.New("the slot was released: choose a time again")
	ErrLimitGarage      = errors.New("you already have two open bookings at this garage")
	ErrLimitPlatform    = errors.New("you have too many open bookings")
	ErrCaptchaRequired  = errors.New("complete the captcha to continue")
	ErrPhotoRejected    = errors.New("the photo is empty, over 5 MB or not a JPEG, PNG or WebP image")
	ErrPhotoLimit       = errors.New("a booking has at most three photos")
	ErrPhotoNotAllowed  = errors.New("a photo can be added only while the booking is requested or confirmed and has not started")
	ErrOwnerOnly        = errors.New("only a garage owner has a chain page")
	ErrOwnerSlugTaken   = errors.New("another owner already uses this chain page address")
	ErrOTPInvalid       = errors.New("the code is wrong")
	ErrOTPExpired       = errors.New("the code has expired")
	ErrOTPTooManyTries  = errors.New("too many wrong codes: ask for a new one")
	ErrOTPResendTooSoon = errors.New("wait before asking for another code")
	ErrCodeLimit        = errors.New("too many codes were sent: start the booking again")
	ErrCodeNotSent      = errors.New("the verification e-mail could not be sent: try again")

	// The lifecycle (Release 14.2).
	ErrCancelWindowClosed = errors.New("the cancellation window has closed: call the garage to change this booking")
	ErrAlreadyConverted   = errors.New("the booking was already converted")
)

// FieldError is a request value the rules refuse, with the JSON name of its
// field and a machine-readable issue (required, invalid, too_long, ...).
type FieldError struct {
	Field   string
	Issue   string
	Message string
}

func (e *FieldError) Error() string { return fmt.Sprintf("%s: %s", e.Field, e.Message) }

func invalid(field, message string) error {
	return &FieldError{Field: field, Issue: "invalid", Message: message}
}

func required(field, message string) error {
	return &FieldError{Field: field, Issue: "required", Message: message}
}

func tooLong(field string, limit int) error {
	return &FieldError{Field: field, Issue: "too_long", Message: fmt.Sprintf("%s is at most %d characters", field, limit)}
}
