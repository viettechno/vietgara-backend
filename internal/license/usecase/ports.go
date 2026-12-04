// Package usecase contains the application use cases of the License
// Management module: trial provisioning, plan changes and plan limits,
// the entitlement cache, plan administration and the subscription expiry
// job. See: FRD Section 3.3, LLD Section 3, Event Design Section 4.
package usecase

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/viettechno/vietgara-backend/internal/license/domain"
	"github.com/viettechno/vietgara-backend/internal/platform/audit"
	platformdb "github.com/viettechno/vietgara-backend/internal/platform/db"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

// Event types produced and consumed by this module (Event Design Section 4).
const (
	EventEntitlementUpdated        = "entitlement.updated"
	EventSubscriptionExpiringSoon  = "subscription.expiring_soon"
	EventSubscriptionStatusChanged = "subscription.status_changed"
)

// Keys of event and audit payloads.
const (
	keyUserID    = "user_id"
	keyPlanCode  = "plan_code"
	keyPlanID    = "plan_id"
	keyStatus    = "status"
	keyAmountDue = "amount_due"
	keyReference = "reference"
	keyRequestID = "request_id"
)

// PlanRepository persists the plan catalogue. Finders return
// domain.ErrPlanNotFound.
type PlanRepository interface {
	// ListPublic returns the plans owners may choose, catalogue order.
	ListPublic(ctx context.Context) ([]*domain.Plan, error)
	// ListAll returns every plan (platform admins).
	ListAll(ctx context.Context) ([]*domain.Plan, error)
	FindByID(ctx context.Context, planID string) (*domain.Plan, error)
	FindByCode(ctx context.Context, code string) (*domain.Plan, error)
	// Create inserts p; a duplicate code yields domain.ErrPlanCodeTaken.
	Create(ctx context.Context, p *domain.Plan) error
	Update(ctx context.Context, p *domain.Plan) error
	// CountSubscribers returns how many subscriptions are on the plan.
	CountSubscribers(ctx context.Context, planID string) (int, error)
	// ListSubscriberIDs returns the owners whose subscription is on the plan.
	ListSubscriberIDs(ctx context.Context, planID string) ([]string, error)
}

// SubscriptionPage is one page of the admin subscription list.
type SubscriptionPage struct {
	Items []SubscriptionSummary
	Total int
}

// SubscriptionSummary is a subscription with its owner's name and e-mail.
type SubscriptionSummary struct {
	Subscription *domain.Subscription
	Email        string
	FullName     string
}

// SubscriptionFilter narrows the admin subscription list.
type SubscriptionFilter struct {
	Query    string
	Status   domain.SubscriptionStatus
	Page     int
	PageSize int
}

// SubscriptionRepository persists subscriptions (one per owner user).
// Reads load the plan too; finders return domain.ErrSubscriptionNotFound.
type SubscriptionRepository interface {
	// CreateIfAbsent inserts s unless the user already has a
	// subscription, and reports whether it inserted.
	CreateIfAbsent(ctx context.Context, s *domain.Subscription) (bool, error)
	FindByUserID(ctx context.Context, userID string) (*domain.Subscription, error)
	// LockByUserID is FindByUserID holding a row lock until the
	// surrounding transaction ends.
	LockByUserID(ctx context.Context, userID string) (*domain.Subscription, error)
	// LockByID locks a subscription by its id.
	LockByID(ctx context.Context, id string) (*domain.Subscription, error)
	// Update persists the mutable fields of s.
	Update(ctx context.Context, s *domain.Subscription) error
	// ListUserIDsDueBefore returns the users whose trial/active/past_due
	// subscription period ends before t.
	ListUserIDsDueBefore(ctx context.Context, t time.Time) ([]string, error)
	// Search lists subscriptions for platform admins.
	Search(ctx context.Context, filter SubscriptionFilter) (*SubscriptionPage, error)
	// NextCreditExpiry is when the user's earliest unused credit lapses, nil
	// when there is none.
	NextCreditExpiry(ctx context.Context, userID string, now time.Time) (*time.Time, error)
}

// EntitlementCache stores entitlements by owner user (LLD Section 3.3).
// Implementations: Redis (Memorystore) and in-memory.
type EntitlementCache interface {
	// Get reports a cache miss with (nil, nil).
	Get(ctx context.Context, userID string) (*domain.Entitlements, error)
	Set(ctx context.Context, e *domain.Entitlements) error
	Delete(ctx context.Context, userID string) error
}

// TransactionCounter counts business documents created per owner and day.
type TransactionCounter interface {
	// TryIncrement adds one to the count of day unless it is already at limit,
	// atomically, and reports whether it did: a refused document is never
	// counted, not even for a moment.
	TryIncrement(ctx context.Context, userID, day string, limit int) (bool, error)
	// Decrement takes one back from the count of day, never below zero: the
	// slot of a document that was refused or not created.
	Decrement(ctx context.Context, userID, day string) error
	Get(ctx context.Context, userID, day string) (int, error)
}

// UsageReader counts an owner's garages and staff across their garages
// (implemented by the Tenant module).
type UsageReader interface {
	OwnerUsage(ctx context.Context, ownerUserID string) (garages, staff int, err error)
}

// GarageOwnerReader resolves the owner of a garage (Tenant module).
type GarageOwnerReader interface {
	GarageOwner(ctx context.Context, garageID string) (string, error)
}

// StockCountAdvisor tells the Inventory module that an owner's garages should
// count their stock from since on (implemented in cmd/server over the
// Inventory use case). It runs in the caller's transaction, so the marker
// exists exactly when the plan change does.
type StockCountAdvisor interface {
	RecommendStockCount(ctx context.Context, ownerUserID string, since time.Time) error
}

// EventPublisher writes domain events to the outbox in the caller's
// transaction.
type EventPublisher interface {
	Publish(ctx context.Context, eventType, garageID, userID string, payload any) error
}

// AuditLogger records audited changes in the caller's transaction.
type AuditLogger interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Transactor runs fn in a scoped transaction (see db.TxManager).
type Transactor interface {
	WithTransaction(ctx context.Context, scope platformdb.Scope, fn func(ctx context.Context) error) error
}

// Option configures the use cases of this module.
type Option func(*options)

type options struct {
	now      func() time.Time
	grace    time.Duration
	location *time.Location
}

// WithClock replaces time.Now, e.g. to simulate time passing in tests.
func WithClock(now func() time.Time) Option {
	return func(o *options) { o.now = now }
}

// WithGracePeriod overrides domain.GracePeriod.
func WithGracePeriod(grace time.Duration) Option {
	return func(o *options) { o.grace = grace }
}

// businessLocation is where "a day" of the transaction limit is counted.
var businessLocation = mustLocation("Asia/Ho_Chi_Minh")

func mustLocation(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		return time.FixedZone("ICT", 7*60*60)
	}

	return loc
}

func newOptions(opts []Option) options {
	o := options{now: time.Now, grace: domain.GracePeriod, location: businessLocation}
	for _, opt := range opts {
		opt(&o)
	}

	return o
}

// today is the business day at now, "20060102".
func (o options) today() string {
	return o.now().In(o.location).Format("20060102")
}

// toAppError classifies err into an *apperror.AppError; op names the
// failed operation for unexpected (internal) errors.
func toAppError(op string, err error) error {
	var invalid domain.InvalidPlanError

	switch {
	case isAppError(err):
		return err
	case errors.Is(err, domain.ErrSubscriptionNotFound):
		return apperror.Wrap(apperror.CodeNotFound, err.Error(), err).WithReason(domain.ReasonNoSubscription)
	case errors.Is(err, domain.ErrPlanNotFound):
		return apperror.Wrap(apperror.CodeNotFound, err.Error(), err)
	case errors.Is(err, domain.ErrPlanNotAvailable):
		return apperror.Wrap(apperror.CodeInvalidArgument, err.Error(), err).WithReason(domain.ReasonPlanNotAvailable)
	case errors.Is(err, domain.ErrPlanCodeTaken):
		return apperror.Wrap(apperror.CodeAlreadyExists, err.Error(), err).WithReason(domain.ReasonPlanCodeTaken).WithField("code", apperror.IssueTaken)
	case errors.As(err, &invalid):
		return apperror.Validation(string(invalid), apperror.IssueInvalid, err.Error())
	case errors.Is(err, domain.ErrInvalidExtension):
		return apperror.Validation("days", apperror.IssueInvalid, err.Error())
	case errors.Is(err, domain.ErrSubscriptionCancelled):
		return apperror.Wrap(apperror.CodeFailedPrecondition, err.Error(), err)
	case isPaymentError(err):
		return paymentAppError(err)
	default:
		return apperror.Internal(op, err)
	}
}

type paymentError struct {
	err    error
	code   apperror.Code
	reason string
}

// paymentErrors maps the payment errors to their code and reason.
var paymentErrors = []paymentError{
	{domain.ErrPaymentRequestNotFound, apperror.CodeNotFound, ""},
	{domain.ErrTrialNotAvailable, apperror.CodeInvalidArgument, domain.ReasonTrialNotAvailable},
	{domain.ErrRequestAlreadyOpen, apperror.CodeAlreadyExists, domain.ReasonRequestAlreadyOpen},
	{domain.ErrRequestNotOpen, apperror.CodeFailedPrecondition, domain.ReasonRequestNotOpen},
	{domain.ErrEvidenceRequired, apperror.CodeInvalidArgument, domain.ReasonEvidenceRequired},
	{domain.ErrMismatchNoteRequired, apperror.CodeInvalidArgument, domain.ReasonMismatchNoteRequired},
	{domain.ErrInvalidDeclaration, apperror.CodeInvalidArgument, ""},
	{domain.ErrCreditExpired, apperror.CodeInvalidArgument, domain.ReasonCreditExpired},
	{domain.ErrPlanHasSubscribers, apperror.CodeInvalidArgument, domain.ReasonPlanHasSubscribers},
	{domain.ErrInvalidAdjustment, apperror.CodeInvalidArgument, ""},
	{domain.ErrInvalidEvidence, apperror.CodeInvalidArgument, ""},
	{domain.ErrInvalidQR, apperror.CodeInvalidArgument, ""},
}

func isPaymentError(err error) bool {
	return slices.ContainsFunc(paymentErrors, func(e paymentError) bool { return errors.Is(err, e.err) })
}

func paymentAppError(err error) error {
	for _, e := range paymentErrors {
		if errors.Is(err, e.err) {
			wrapped := apperror.Wrap(e.code, err.Error(), err)
			if e.reason != "" {
				wrapped = wrapped.WithReason(e.reason)
			}

			return wrapped
		}
	}

	return err
}

func isAppError(err error) bool {
	_, ok := apperror.As(err)

	return ok
}

// limitReached builds the PLAN_LIMIT_REACHED error of limit.
func limitReached(limit domain.LimitType, allowed int) error {
	return apperror.New(apperror.CodeFailedPrecondition, "your plan allows at most "+strconv.Itoa(allowed)+" for "+string(limit)+"; upgrade to add more").
		WithReason(domain.ReasonPlanLimitReached).WithField(string(limit), "limit_reached")
}
