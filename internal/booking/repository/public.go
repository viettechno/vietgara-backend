package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
)

const ownerSlugIndex = "idx_booking_owner_pages_slug_unique"

// LockContact takes a transaction-scoped advisory lock on the contact (LLD 12.4):
// it comes before the lock of a day, so no two transactions wait on each other.
func (r *PostgresRepository) LockContact(ctx context.Context, contactHash []byte) error {
	key := fmt.Sprintf("booking-contact:%x", contactHash)

	if _, err := r.q(ctx).Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, key); err != nil {
		return fmt.Errorf("lock booking contact: %w", err)
	}

	return nil
}

// CountOpen counts the garage's verified open bookings of the contact.
func (r *PostgresRepository) CountOpen(
	ctx context.Context, garageID string, contactHash []byte, excludeID string, asOf time.Time,
) (int, error) {
	var n int

	err := r.q(ctx).QueryRow(ctx, `
		SELECT count(*)::int FROM bookings
		WHERE garage_id = $1 AND contact_hash = $2 AND status IN ('requested', 'confirmed') AND starts_at > $3
			AND ($4::uuid IS NULL OR id <> $4)`,
		garageID, contactHash, asOf, optionalUUID(excludeID)).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count open bookings of contact: %w", err)
	}

	return n, nil
}

// CountOpenPlatform counts the verified open bookings of the contact across
// every garage, through count_open_bookings_by_contact().
func (r *PostgresRepository) CountOpenPlatform(ctx context.Context, contactHash []byte, excludeID string, asOf time.Time) (int, error) {
	var n int

	err := r.q(ctx).QueryRow(ctx, `SELECT count_open_bookings_by_contact($1, $2::uuid, $3)`,
		contactHash, optionalUUID(excludeID), asOf).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count open bookings of contact across garages: %w", err)
	}

	return n, nil
}

// CountNoShows counts the contact's no-show bookings in the garage.
func (r *PostgresRepository) CountNoShows(ctx context.Context, garageID string, contactHash []byte) (int, error) {
	var n int

	err := r.q(ctx).QueryRow(ctx, `
		SELECT count(*)::int FROM bookings WHERE garage_id = $1 AND contact_hash = $2 AND status = 'no_show'`,
		garageID, contactHash).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count no-show bookings of contact: %w", err)
	}

	return n, nil
}

// BookingIDsOfCustomer lists the ids of the customer's bookings.
func (r *PostgresRepository) BookingIDsOfCustomer(ctx context.Context, garageID, customerID string) ([]string, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT id::text FROM bookings WHERE garage_id = $1 AND customer_id = $2 ORDER BY id`, garageID, customerID)
	if err != nil {
		return nil, fmt.Errorf("list bookings of customer: %w", err)
	}
	defer rows.Close()

	var ids []string

	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan booking id: %w", err)
		}

		ids = append(ids, id)
	}

	return ids, rows.Err()
}

// FindGarageBySlug resolves a public page address to its garage through
// find_booking_garage_by_slug().
func (r *PostgresRepository) FindGarageBySlug(ctx context.Context, slug string) (string, error) {
	var garageID *string

	if err := r.q(ctx).QueryRow(ctx, `SELECT find_booking_garage_by_slug($1)`, slug).Scan(&garageID); err != nil {
		return "", fmt.Errorf("find booking page: %w", err)
	}

	if garageID == nil {
		return "", domain.ErrPageNotFound
	}

	return *garageID, nil
}

// FindGarageOfBooking resolves a booking id to its garage through
// find_booking_garage().
func (r *PostgresRepository) FindGarageOfBooking(ctx context.Context, bookingID string) (string, error) {
	if uuid.Validate(bookingID) != nil {
		return "", domain.ErrBookingNotFound
	}

	var garageID *string

	if err := r.q(ctx).QueryRow(ctx, `SELECT find_booking_garage($1)`, bookingID).Scan(&garageID); err != nil {
		return "", fmt.Errorf("find garage of booking: %w", err)
	}

	if garageID == nil {
		return "", domain.ErrBookingNotFound
	}

	return *garageID, nil
}

// FindOwnerGarages lists the garages of the owner's chain page through
// find_booking_owner_garages().
func (r *PostgresRepository) FindOwnerGarages(ctx context.Context, slug string) ([]string, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT find_booking_owner_garages($1)`, slug)
	if err != nil {
		return nil, fmt.Errorf("find garages of owner page: %w", err)
	}
	defer rows.Close()

	var ids []string

	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan garage id: %w", err)
		}

		ids = append(ids, id)
	}

	return ids, rows.Err()
}

// TryLockJob takes a transaction-scoped advisory lock on the job without waiting.
func (r *PostgresRepository) TryLockJob(ctx context.Context, name string) (bool, error) {
	var locked bool

	err := r.q(ctx).QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1, 0))`, "booking-job:"+name).Scan(&locked)
	if err != nil {
		return false, fmt.Errorf("lock booking job: %w", err)
	}

	return locked, nil
}

// DeleteExpiredUnverified deletes the unverified bookings whose hold ended before
// cutoff, through delete_expired_unverified_bookings().
func (r *PostgresRepository) DeleteExpiredUnverified(ctx context.Context, cutoff time.Time) (int, error) {
	var n int

	if err := r.q(ctx).QueryRow(ctx, `SELECT delete_expired_unverified_bookings($1)`, cutoff).Scan(&n); err != nil {
		return 0, fmt.Errorf("delete unverified bookings: %w", err)
	}

	return n, nil
}

// GetOwnerPage returns the owner's chain page slug, empty when none.
func (r *PostgresRepository) GetOwnerPage(ctx context.Context, ownerUserID string) (string, error) {
	var slug string

	err := r.q(ctx).QueryRow(ctx, `SELECT slug FROM booking_owner_pages WHERE owner_user_id = $1`, ownerUserID).Scan(&slug)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}

	if err != nil {
		return "", fmt.Errorf("read booking owner page: %w", err)
	}

	return slug, nil
}

// SaveOwnerPage sets the owner's slug, or removes the page when it is empty.
func (r *PostgresRepository) SaveOwnerPage(ctx context.Context, ownerUserID, slug string) error {
	if slug == "" {
		if _, err := r.q(ctx).Exec(ctx, `DELETE FROM booking_owner_pages WHERE owner_user_id = $1`, ownerUserID); err != nil {
			return fmt.Errorf("delete booking owner page: %w", err)
		}

		return nil
	}

	_, err := r.q(ctx).Exec(ctx, `
		INSERT INTO booking_owner_pages (owner_user_id, slug) VALUES ($1, $2)
		ON CONFLICT (owner_user_id) DO UPDATE SET slug = EXCLUDED.slug`, ownerUserID, slug)

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolation && pgErr.ConstraintName == ownerSlugIndex {
		return domain.ErrOwnerSlugTaken
	}

	if err != nil {
		return fmt.Errorf("save booking owner page: %w", err)
	}

	return nil
}

// optionalUUID is nil for an empty id, so that a query can leave it out.
func optionalUUID(id string) *string {
	if id == "" {
		return nil
	}

	return &id
}
