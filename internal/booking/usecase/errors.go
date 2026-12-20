package usecase

import (
	"errors"
	"time"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	platformdb "github.com/viettechno/vietgara-backend/internal/platform/db"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

// Reasons the client translates (API Specification Section 17.4).
const (
	ReasonSlotFull          = "BOOKING_SLOT_FULL"
	ReasonInvalidTransition = "BOOKING_INVALID_TRANSITION"
	ReasonJobInactive       = "JOB_INACTIVE"
	// The refusals of resources (Release 14.3, API Specification Section 17.4).
	ReasonBayConflict        = "BOOKING_BAY_CONFLICT"
	ReasonTechnicianConflict = "BOOKING_TECHNICIAN_CONFLICT"
	ReasonBayInUse           = "BAY_IN_USE"
	// ReasonCustomerInactive is the refusal to confirm a booking whose customer is
	// deactivated: staff reactivate the customer first (D7).
	ReasonCustomerInactive = "CUSTOMER_INACTIVE"
	// ReasonVehicleInactive is the refusal to book or convert with a vehicle of
	// the customer that staff deactivated: they reactivate it first.
	ReasonVehicleInactive = "VEHICLE_INACTIVE"

	// The reasons of the public flow (API Specification Section 17.4).
	ReasonPageNotFound       = "BOOKING_PAGE_NOT_FOUND"
	ReasonHoldExpired        = "BOOKING_HOLD_EXPIRED"
	ReasonLimitGarage        = "BOOKING_LIMIT_GARAGE"
	ReasonLimitPlatform      = "BOOKING_LIMIT_PLATFORM"
	ReasonCaptchaRequired    = "CAPTCHA_REQUIRED"
	ReasonPhotoLimit         = "BOOKING_PHOTO_LIMIT"
	ReasonPhotoNotAllowed    = "BOOKING_PHOTO_NOT_ALLOWED"
	ReasonOwnerOnly          = "OWNER_ONLY"
	ReasonCancelWindowClosed = "BOOKING_CANCEL_WINDOW_CLOSED"
	ReasonAlreadyConverted   = "BOOKING_ALREADY_CONVERTED"
	ReasonOTPInvalid         = "OTP_INVALID"
	ReasonOTPExpired         = "OTP_EXPIRED"
	ReasonOTPTooManyAttempts = "OTP_TOO_MANY_ATTEMPTS"
	ReasonOTPResendTooSoon   = "OTP_RESEND_TOO_SOON"
	// ReasonCodeLimit is the refusal of one more verification e-mail: a booking
	// has at most 4 codes and an address at most 6 an hour.
	ReasonCodeLimit = "BOOKING_CODE_LIMIT"
	// ReasonEmailSendFailed is a verification e-mail the mail sender did not
	// accept: nothing was counted, so the visitor can ask again at once.
	ReasonEmailSendFailed = "EMAIL_SEND_FAILED"
)

// bookingMoved is the error returned when a booking, read under its row lock, is on a day
// whose lock the request does not hold: a move came between the reads. The
// request is run again in a new transaction (platformdb.ErrRetryTransaction) and
// takes the locks of the days in order; should the booking move again, the client
// is told to try again.
func bookingMoved() error {
	return apperror.Wrap(apperror.CodeUnavailable, "the booking was moved meanwhile, try again", platformdb.ErrRetryTransaction)
}

// toAppError classifies err into an *apperror.AppError; op names the failed
// operation for unexpected (internal) errors.
func toAppError(op string, err error) error {
	if _, ok := apperror.As(err); ok {
		return err
	}

	if field, ok := errors.AsType[*domain.FieldError](err); ok {
		return apperror.Validation(field.Field, field.Issue, field.Message)
	}

	if tooSoon, ok := errors.AsType[*resendTooSoonError](err); ok {
		return apperror.Wrap(apperror.CodeResourceExhausted, tooSoon.Error(), err).
			WithReason(ReasonOTPResendTooSoon).WithField("resendAvailableAt", tooSoon.resendAt.UTC().Format(time.RFC3339))
	}

	if appErr := classified(err); appErr != nil {
		return appErr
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
	case errors.Is(err, domain.ErrCustomerInactive):
		return apperror.Wrap(apperror.CodeFailedPrecondition, err.Error(), err).WithReason(ReasonCustomerInactive)
	case errors.Is(err, domain.ErrVehicleInactive):
		return apperror.Wrap(apperror.CodeFailedPrecondition, err.Error(), err).WithReason(ReasonVehicleInactive)
	case errors.Is(err, domain.ErrJobNotFound):
		return apperror.Wrap(apperror.CodeInvalidArgument, err.Error(), err).WithField("jobIds", apperror.IssueInvalid)
	case errors.Is(err, domain.ErrJobInactive):
		return apperror.Wrap(apperror.CodeFailedPrecondition, err.Error(), err).WithReason(ReasonJobInactive)
	default:
		return apperror.Wrap(apperror.CodeInternal, op, err)
	}
}

// classified is the refusal err stands for in the public flow or in the
// resources, nil for any other error.
func classified(err error) *apperror.AppError {
	if appErr := publicError(err); appErr != nil {
		return appErr
	}

	return resourceError(err)
}

// publicRule says how a refusal of the public flow reaches the client.
type publicRule struct {
	err    error
	code   apperror.Code
	reason string
	// field and issue name the request value that is refused, when one is.
	field, issue string
}

// publicRules are the refusals of the public flow and of the owner's page (API
// Specification Section 17.4), in the order they are tried.
var publicRules = []publicRule{
	{err: domain.ErrPageNotFound, code: apperror.CodeNotFound, reason: ReasonPageNotFound},
	{err: domain.ErrCancelWindowClosed, code: apperror.CodeFailedPrecondition, reason: ReasonCancelWindowClosed},
	{err: domain.ErrAlreadyConverted, code: apperror.CodeFailedPrecondition, reason: ReasonAlreadyConverted},
	{err: domain.ErrHoldExpired, code: apperror.CodeFailedPrecondition, reason: ReasonHoldExpired},
	{err: domain.ErrLimitGarage, code: apperror.CodeFailedPrecondition, reason: ReasonLimitGarage},
	{err: domain.ErrLimitPlatform, code: apperror.CodeFailedPrecondition, reason: ReasonLimitPlatform},
	{err: domain.ErrCaptchaRequired, code: apperror.CodeFailedPrecondition, reason: ReasonCaptchaRequired},
	{err: domain.ErrPhotoLimit, code: apperror.CodeFailedPrecondition, reason: ReasonPhotoLimit},
	{err: domain.ErrPhotoNotAllowed, code: apperror.CodeFailedPrecondition, reason: ReasonPhotoNotAllowed},
	{err: domain.ErrPhotoRejected, code: apperror.CodeInvalidArgument, reason: apperror.ReasonValidation, field: "file", issue: apperror.IssueInvalid},
	{err: domain.ErrOwnerOnly, code: apperror.CodePermissionDenied, reason: ReasonOwnerOnly},
	{err: domain.ErrOwnerSlugTaken, code: apperror.CodeAlreadyExists, field: "slug", issue: apperror.IssueTaken},
	{err: domain.ErrOTPInvalid, code: apperror.CodeInvalidArgument, reason: ReasonOTPInvalid, field: "code", issue: apperror.IssueInvalid},
	{err: domain.ErrOTPExpired, code: apperror.CodeInvalidArgument, reason: ReasonOTPExpired, field: "code", issue: "expired"},
	{err: domain.ErrOTPTooManyTries, code: apperror.CodeResourceExhausted, reason: ReasonOTPTooManyAttempts},
	{err: domain.ErrOTPResendTooSoon, code: apperror.CodeResourceExhausted, reason: ReasonOTPResendTooSoon},
	{err: domain.ErrCodeLimit, code: apperror.CodeResourceExhausted, reason: ReasonCodeLimit},
	{err: domain.ErrCodeNotSent, code: apperror.CodeUnavailable, reason: ReasonEmailSendFailed},
}

// publicError classifies a refusal of the public flow, or returns nil.
func publicError(err error) *apperror.AppError {
	for _, rule := range publicRules {
		if !errors.Is(err, rule.err) {
			continue
		}

		appErr := apperror.Wrap(rule.code, err.Error(), err)
		if rule.reason != "" {
			appErr = appErr.WithReason(rule.reason)
		}

		if rule.field != "" {
			appErr = appErr.WithField(rule.field, rule.issue)
		}

		// A customer refused by the window is given the garage's phone.
		if closed, ok := errors.AsType[*cancelWindowClosedError](err); ok && closed.phone != "" {
			appErr = appErr.WithField("garagePhone", closed.phone)
		}

		return appErr
	}

	return nil
}

// resourceError classifies a refusal of bays and technicians (Release 14.3), or
// returns nil. A conflict names the booking that holds the bay or the technician
// in the detail conflictBookingId; a bay in use lists up to 20 of its bookings in
// details with the field bookingIds, one id each.
func resourceError(err error) *apperror.AppError {
	if conflict, ok := errors.AsType[*domain.ConflictError](err); ok {
		reason := ReasonBayConflict
		if errors.Is(conflict.Err, domain.ErrTechnicianConflict) {
			reason = ReasonTechnicianConflict
		}

		return apperror.Wrap(apperror.CodeFailedPrecondition, err.Error(), err).WithReason(reason).
			WithField("conflictBookingId", conflict.BookingID)
	}

	if inUse, ok := errors.AsType[*domain.BayInUseError](err); ok {
		appErr := apperror.Wrap(apperror.CodeFailedPrecondition, err.Error(), err).WithReason(ReasonBayInUse)
		for _, id := range inUse.BookingIDs {
			appErr = appErr.WithField("bookingIds", id)
		}

		return appErr
	}

	switch {
	case errors.Is(err, domain.ErrBayNotFound):
		return apperror.Wrap(apperror.CodeNotFound, err.Error(), err)
	case errors.Is(err, domain.ErrBayNameTaken):
		return apperror.Wrap(apperror.CodeAlreadyExists, err.Error(), err).WithField("bay.name", apperror.IssueTaken)
	case errors.Is(err, domain.ErrTechnicianNotStaff):
		return apperror.Validation("technicianId", apperror.IssueInvalid, err.Error())
	default:
		return nil
	}
}
