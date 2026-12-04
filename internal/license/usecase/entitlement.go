package usecase

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/viettechno/vietgara-backend/internal/license/domain"
	"github.com/viettechno/vietgara-backend/internal/middleware"
	"github.com/viettechno/vietgara-backend/internal/platform/access"
	"github.com/viettechno/vietgara-backend/internal/platform/feature"
)

// EntitlementUseCase answers "what may this owner's garages use right now?"
// from the entitlement cache, falling back to the subscription on a miss
// (LLD 3.3). It implements the LLD's EntitlementChecker, the license
// enforcement of the request middleware and the Tenant module's limits.
type EntitlementUseCase struct {
	subscriptions SubscriptionRepository
	cache         EntitlementCache
	owners        GarageOwnerReader
	counter       TransactionCounter
	trials        *SubscriptionUseCase
	opts          options
}

// NewEntitlementUseCase wires the entitlement use case.
func NewEntitlementUseCase(
	subscriptions SubscriptionRepository, cache EntitlementCache, owners GarageOwnerReader,
	counter TransactionCounter, trials *SubscriptionUseCase, opts ...Option,
) *EntitlementUseCase {
	return &EntitlementUseCase{
		subscriptions: subscriptions, cache: cache, owners: owners, counter: counter, trials: trials, opts: newOptions(opts),
	}
}

// Get returns the owner's entitlements. Cache failures are logged and
// served from the database so licensing never takes the API down.
func (uc *EntitlementUseCase) Get(ctx context.Context, userID string) (*domain.Entitlements, error) {
	cached, err := uc.cache.Get(ctx, userID)
	if err != nil {
		slog.Warn("license: reading the entitlement cache failed", "user_id", userID, "error", err)
	}

	// An entry cached before CountedKinds existed lacks it (nil; a plan that
	// counts nothing caches an empty list): read the database instead.
	if cached != nil && cached.CountedKinds != nil {
		return cached, nil
	}

	sub, err := uc.subscriptions.FindByUserID(ctx, userID)
	if err != nil {
		return nil, toAppError("load entitlements", err)
	}

	e := domain.NewEntitlements(sub)
	if err := uc.cache.Set(ctx, e); err != nil {
		slog.Warn("license: writing the entitlement cache failed", "user_id", userID, "error", err)
	}

	return e, nil
}

// GaragePlan is the garage's plan as its members see it (the owner's
// subscription) with the owner's current usage; domain.ErrSubscriptionNotFound
// when the owner has none. The caller leaves out what concerns payment.
func (uc *EntitlementUseCase) GaragePlan(ctx context.Context, garageID string) (*domain.Subscription, Usage, error) {
	owner, err := uc.garageOwner(ctx, garageID)
	if err != nil {
		return nil, Usage{}, err
	}

	sub, err := uc.subscriptions.FindByUserID(ctx, owner)
	if err != nil {
		return nil, Usage{}, toAppError("get subscription", err)
	}

	usage, err := uc.trials.Usage(ctx, owner)
	if err != nil {
		return nil, Usage{}, err
	}

	return sub, usage, nil
}

// Invalidate drops the owner's cache entry.
func (uc *EntitlementUseCase) Invalidate(ctx context.Context, userID string) error {
	return uc.cache.Delete(ctx, userID)
}

// HasFeature implements feature.Checker: it reports whether the plan of the
// garage's owner includes f. An owner without a subscription yet is not
// restricted.
func (uc *EntitlementUseCase) HasFeature(ctx context.Context, garageID string, f feature.Feature) (bool, error) {
	owner, err := uc.garageOwner(ctx, garageID)
	if err != nil {
		return false, err
	}

	e, err := uc.Get(ctx, owner)
	if err != nil {
		if errors.Is(err, domain.ErrSubscriptionNotFound) {
			return true, nil
		}

		return false, err
	}

	return e.Includes(f), nil
}

// License implements middleware.LicenseChecker from the garage owner's
// subscription: the mode and the features the plan excludes. An owner without
// a subscription yet is not blocked.
func (uc *EntitlementUseCase) License(ctx context.Context, garageID string) (middleware.License, error) {
	owner, err := uc.garageOwner(ctx, garageID)
	if err != nil {
		return middleware.License{}, err
	}

	e, err := uc.Get(ctx, owner)
	if err != nil {
		if errors.Is(err, domain.ErrSubscriptionNotFound) {
			return middleware.License{}, nil
		}

		return middleware.License{}, err
	}

	l := middleware.License{Excluded: e.ExcludedFeatures}

	switch {
	case !e.Status.AllowsReads():
		l.Mode = middleware.LicenseLocked
	case !e.Status.AllowsWrites():
		l.Mode = middleware.LicenseReadOnly
	default:
		l.Mode = middleware.LicenseFull
	}

	return l, nil
}

// CheckLimit refuses a new garage or staff member once current usage
// reached the owner's plan limit (the Tenant module's LimitChecker, through
// an adapter in cmd/server). An owner without an active garage starts their
// trial here when the new thing is a garage, in the transaction that creates
// it (FR-LIC-01); an owner who has a subscription keeps it. They cannot have
// staff before a garage.
func (uc *EntitlementUseCase) CheckLimit(ctx context.Context, ownerID string, limitType domain.LimitType, current int) error {
	var (
		e   *domain.Entitlements
		err error
	)

	if limitType == domain.LimitGarages && current == 0 {
		// Not through the cache: the transaction may still roll back, and an
		// entry may outlive a subscription that migration 114 deleted.
		var sub *domain.Subscription

		if sub, err = uc.trials.StartTrial(ctx, ownerID); err == nil {
			e = domain.NewEntitlements(sub)
		}
	} else {
		e, err = uc.Get(ctx, ownerID)
	}

	if err != nil {
		return err
	}

	within, err := e.WithinLimit(limitType, current)
	if err != nil {
		return toAppError("check limit", err)
	}

	if !within {
		allowed, _ := e.Limit(limitType)

		return limitReached(limitType, allowed)
	}

	return nil
}

// releaseTimeout bounds the give-back of a count, which runs on the error path
// of a request that has already failed.
const releaseTimeout = 3 * time.Second

// ConsumeTransaction counts one business document of kind (quote,
// repair_order or settlement) created by the owner's garages today and
// refuses it once the plan's daily limit is reached (a refused document is
// never counted). A kind the plan does not count is neither counted nor
// limited (FR-LIC-02).
//
// It returns release, which the document modules call when the document is
// not created after all (a later step failed, so the request rolls back): it
// takes back exactly the count made here, from the day it was counted on. It
// reads nothing else, so it works while the request's transaction is aborted;
// it is best effort, logs a failure and never hides the error that caused it.
// Calling it twice gives the count back once. release is never nil.
func (uc *EntitlementUseCase) ConsumeTransaction(ctx context.Context, ownerID, kind string) (release func(context.Context), err error) {
	e, err := uc.Get(ctx, ownerID)
	if err != nil {
		return nil, err
	}

	if !e.CountsTransaction(domain.TransactionKind(kind)) {
		return func(context.Context) {}, nil
	}

	day := uc.opts.today()

	counted, err := uc.counter.TryIncrement(ctx, ownerID, day, e.MaxTransactionsPerDay)
	if err != nil {
		return nil, toAppError("count transaction", err)
	}

	if !counted {
		return nil, limitReached(domain.LimitTransactions, e.MaxTransactionsPerDay)
	}

	var once sync.Once

	return func(ctx context.Context) {
		// A second call must not take back the count of another document.
		once.Do(func() {
			// The request may be cancelled by now; the count must still be given back.
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseTimeout)
			defer cancel()

			if err := uc.counter.Decrement(ctx, ownerID, day); err != nil {
				slog.Warn("license: giving a transaction back failed", "user_id", ownerID, "kind", kind, "error", err)
			}
		})
	}, nil
}

// garageOwner reads the owner from the request's authorized access, or
// asks the Tenant module.
func (uc *EntitlementUseCase) garageOwner(ctx context.Context, garageID string) (string, error) {
	if user, ok := access.FromContext(ctx); ok && user.GarageID == garageID && user.OwnerUserID != "" {
		return user.OwnerUserID, nil
	}

	owner, err := uc.owners.GarageOwner(ctx, garageID)
	if err != nil {
		return "", toAppError("find garage owner", err)
	}

	return owner, nil
}
