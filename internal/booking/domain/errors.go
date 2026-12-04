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
