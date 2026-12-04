package usecase

import (
	"errors"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

// Reasons the client translates (API Specification Section 17.4).
const (
	ReasonSlotFull          = "BOOKING_SLOT_FULL"
	ReasonInvalidTransition = "BOOKING_INVALID_TRANSITION"
	ReasonJobInactive       = "JOB_INACTIVE"
)

// toAppError classifies err into an *apperror.AppError; op names the failed
// operation for unexpected (internal) errors.
func toAppError(op string, err error) error {
	if _, ok := apperror.As(err); ok {
		return err
	}

	if field, ok := errors.AsType[*domain.FieldError](err); ok {
		return apperror.Validation(field.Field, field.Issue, field.Message)
	}

	switch {
	case errors.Is(err, domain.ErrSettingsIncomplete):
		return apperror.Validation("settings", apperror.IssueRequired, err.Error())
	case errors.Is(err, domain.ErrSlugTaken):
		return apperror.Wrap(apperror.CodeAlreadyExists, err.Error(), err).WithField("settings.slug", apperror.IssueTaken)
	case errors.Is(err, domain.ErrBlockedNotFound), errors.Is(err, domain.ErrBookingNotFound),
		errors.Is(err, domain.ErrCustomerNotFound), errors.Is(err, domain.ErrVehicleNotFound):
		return apperror.Wrap(apperror.CodeNotFound, err.Error(), err)
	case errors.Is(err, domain.ErrInvalidTransition):
		return apperror.Wrap(apperror.CodeFailedPrecondition, err.Error(), err).WithReason(ReasonInvalidTransition)
	case errors.Is(err, domain.ErrCustomerInactive), errors.Is(err, domain.ErrVehicleInactive):
		return apperror.Wrap(apperror.CodeFailedPrecondition, err.Error(), err)
	case errors.Is(err, domain.ErrJobNotFound):
		return apperror.Wrap(apperror.CodeInvalidArgument, err.Error(), err).WithField("jobIds", apperror.IssueInvalid)
	case errors.Is(err, domain.ErrJobInactive):
		return apperror.Wrap(apperror.CodeFailedPrecondition, err.Error(), err).WithReason(ReasonJobInactive)
	default:
		return apperror.Wrap(apperror.CodeInternal, op, err)
	}
}
