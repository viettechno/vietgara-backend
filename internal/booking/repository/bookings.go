package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/viettechno/vietgara-backend/internal/booking/domain"
	"github.com/viettechno/vietgara-backend/internal/booking/usecase"
)

const bookingColumns = `id, garage_id, status, source, starts_at, ends_at, customer_id, vehicle_id, contact_name, contact_email,
	contact_phone, contact_hash, vehicle_plate, job_ids, description, hold_expires_at, locale, confirmed_at, arrived_at,
	reminder_sent_at, rescheduled_at, cancelled_by, status_reason, converted_to_type, converted_to_id, phone_conflict_customer_id,
	created_at, updated_at`

func scanBooking(row pgx.Row) (*domain.Booking, error) {
	var (
		b              domain.Booking
		status, source string
	)

	err := row.Scan(&b.ID, &b.GarageID, &status, &source, &b.StartsAt, &b.EndsAt, &b.CustomerID, &b.VehicleID,
		&b.ContactName, &b.ContactEmail, &b.ContactPhone, &b.ContactHash, &b.VehiclePlate, &b.JobIDs, &b.Description,
		&b.HoldExpiresAt, &b.Locale, &b.ConfirmedAt, &b.ArrivedAt, &b.ReminderSentAt, &b.RescheduledAt, &b.CancelledBy,
		&b.StatusReason, &b.ConvertedToType, &b.ConvertedToID, &b.PhoneConflictCustomerID, &b.CreatedAt, &b.UpdatedAt)
	if err != nil {
		return nil, err
	}

	b.Status, b.Source = domain.Status(status), domain.Source(source)
	b.StartsAt, b.EndsAt = b.StartsAt.UTC(), b.EndsAt.UTC()

	return &b, nil
}

// CreateBooking inserts the booking and fills its times.
func (r *PostgresRepository) CreateBooking(ctx context.Context, b *domain.Booking) error {
	err := r.q(ctx).QueryRow(ctx, `
		INSERT INTO bookings (id, garage_id, status, source, starts_at, ends_at, customer_id, vehicle_id, contact_name,
			contact_email, contact_phone, contact_hash, vehicle_plate, job_ids, description, hold_expires_at, locale,
			confirmed_at, arrived_at, reminder_sent_at, rescheduled_at, cancelled_by, status_reason, converted_to_type,
			converted_to_id, phone_conflict_customer_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26)
		RETURNING created_at, updated_at`,
		b.ID, b.GarageID, b.Status, b.Source, b.StartsAt, b.EndsAt, b.CustomerID, b.VehicleID, b.ContactName,
		b.ContactEmail, b.ContactPhone, b.ContactHash, b.VehiclePlate, b.JobIDs, b.Description, b.HoldExpiresAt, b.Locale,
		b.ConfirmedAt, b.ArrivedAt, b.ReminderSentAt, b.RescheduledAt, b.CancelledBy, b.StatusReason, b.ConvertedToType,
		b.ConvertedToID, b.PhoneConflictCustomerID).Scan(&b.CreatedAt, &b.UpdatedAt)
	if err != nil {
		return fmt.Errorf("create booking: %w", err)
	}

	return nil
}

// FindBooking returns the booking, or domain.ErrBookingNotFound.
func (r *PostgresRepository) FindBooking(ctx context.Context, garageID, id string, forUpdate bool) (*domain.Booking, error) {
	sql := `SELECT ` + bookingColumns + ` FROM bookings WHERE garage_id = $1 AND id = $2`
	if forUpdate {
		sql += ` FOR UPDATE`
	}

	b, err := scanBooking(r.q(ctx).QueryRow(ctx, sql, garageID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrBookingNotFound
	}

	if err != nil {
		return nil, fmt.Errorf("find booking: %w", err)
	}

	return b, nil
}

// SaveBooking writes every mutable column of the booking.
func (r *PostgresRepository) SaveBooking(ctx context.Context, b *domain.Booking) error {
	err := r.q(ctx).QueryRow(ctx, `
		UPDATE bookings SET status = $3, starts_at = $4, ends_at = $5, customer_id = $6, vehicle_id = $7,
			contact_name = $8, contact_email = $9, contact_phone = $10, contact_hash = $11, vehicle_plate = $12,
			job_ids = $13, description = $14, hold_expires_at = $15, locale = $16, confirmed_at = $17, arrived_at = $18,
			reminder_sent_at = $19, rescheduled_at = $20, cancelled_by = $21, status_reason = $22,
			converted_to_type = $23, converted_to_id = $24, phone_conflict_customer_id = $25
		WHERE garage_id = $1 AND id = $2 RETURNING updated_at`,
		b.GarageID, b.ID, b.Status, b.StartsAt, b.EndsAt, b.CustomerID, b.VehicleID, b.ContactName, b.ContactEmail,
		b.ContactPhone, b.ContactHash, b.VehiclePlate, b.JobIDs, b.Description, b.HoldExpiresAt, b.Locale, b.ConfirmedAt,
		b.ArrivedAt, b.ReminderSentAt, b.RescheduledAt, b.CancelledBy, b.StatusReason, b.ConvertedToType,
		b.ConvertedToID, b.PhoneConflictCustomerID).Scan(&b.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrBookingNotFound
	}

	if err != nil {
		return fmt.Errorf("save booking: %w", err)
	}

	return nil
}

// ListBookings returns the bookings starting in [from, to), earliest first.
func (r *PostgresRepository) ListBookings(
	ctx context.Context, garageID string, from, to time.Time, status domain.Status,
) ([]*domain.Booking, error) {
	rows, err := r.q(ctx).Query(ctx, `
		SELECT `+bookingColumns+` FROM bookings
		WHERE garage_id = $1 AND starts_at >= $2 AND starts_at < $3
			AND (CASE WHEN $4::text = '' THEN status <> 'pending_verification' ELSE status::text = $4 END)
		ORDER BY starts_at, created_at, id`, garageID, from, to, string(status))
	if err != nil {
		return nil, fmt.Errorf("list bookings: %w", err)
	}
	defer rows.Close()

	var out []*domain.Booking

	for rows.Next() {
		b, err := scanBooking(rows)
		if err != nil {
			return nil, fmt.Errorf("scan booking: %w", err)
		}

		out = append(out, b)
	}

	return out, rows.Err()
}

// HeldIntervals returns the intervals of the bookings that hold a place and
// overlap [from, to), leaving out the booking excludeID (empty for none).
func (r *PostgresRepository) HeldIntervals(
	ctx context.Context, garageID string, from, to, now time.Time, excludeID string,
) ([]usecase.Interval, error) {
	var exclude *string
	if excludeID != "" {
		exclude = &excludeID
	}

	rows, err := r.q(ctx).Query(ctx, `
		SELECT starts_at, ends_at FROM bookings
		WHERE garage_id = $1 AND starts_at < $3 AND ends_at > $2 AND ($5::uuid IS NULL OR id <> $5) AND `+fmt.Sprintf(heldStatuses, 4),
		garageID, from, to, now, exclude)
	if err != nil {
		return nil, fmt.Errorf("list held bookings: %w", err)
	}
	defer rows.Close()

	var out []usecase.Interval

	for rows.Next() {
		var i usecase.Interval
		if err := rows.Scan(&i.StartsAt, &i.EndsAt); err != nil {
			return nil, fmt.Errorf("scan held booking: %w", err)
		}

		out = append(out, i)
	}

	return out, rows.Err()
}

// CountHeld counts the bookings that hold a place and overlap [start, end).
func (r *PostgresRepository) CountHeld(ctx context.Context, garageID string, start, end, now time.Time, excludeID string) (int, error) {
	var exclude *string
	if excludeID != "" {
		exclude = &excludeID
	}

	var n int

	err := r.q(ctx).QueryRow(ctx, `
		SELECT count(*)::int FROM bookings
		WHERE garage_id = $1 AND starts_at < $3 AND ends_at > $2 AND ($5::uuid IS NULL OR id <> $5) AND `+fmt.Sprintf(heldStatuses, 4),
		garageID, start, end, now, exclude).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count held bookings: %w", err)
	}

	return n, nil
}

// LockDay takes a transaction-scoped advisory lock on the garage and the local
// day (LLD 12.4).
func (r *PostgresRepository) LockDay(ctx context.Context, garageID string, day time.Time) error {
	key := "booking:" + garageID + ":" + day.Format(time.DateOnly)

	if _, err := r.q(ctx).Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, key); err != nil {
		return fmt.Errorf("lock booking day: %w", err)
	}

	return nil
}

// AnonymizeCustomer replaces the contact details, the plate and the description
// and the reason of a rejection or cancellation, which staff type freely, of
// the customer's bookings with placeholders (PD-06, FR-CUS-05). It is idempotent.
func (r *PostgresRepository) AnonymizeCustomer(ctx context.Context, garageID, customerID string) error {
	_, err := r.q(ctx).Exec(ctx, `
		UPDATE bookings SET contact_name = $3, contact_email = NULL, contact_phone = NULL, contact_hash = NULL,
			vehicle_plate = $4, description = '', status_reason = NULL
		WHERE garage_id = $1 AND customer_id = $2
			AND (contact_name <> $3 OR contact_email IS NOT NULL OR contact_phone IS NOT NULL OR contact_hash IS NOT NULL
				OR vehicle_plate <> $4 OR description <> '' OR status_reason IS NOT NULL)`,
		garageID, customerID, domain.AnonymizedName, domain.AnonymizedPlate)
	if err != nil {
		return fmt.Errorf("anonymize bookings of customer: %w", err)
	}

	return nil
}

// FindBookingByDocument returns the booking that was converted to the quote or
// repair order, or domain.ErrBookingNotFound.
func (r *PostgresRepository) FindBookingByDocument(ctx context.Context, garageID, documentType, documentID string) (*domain.Booking, error) {
	b, err := scanBooking(r.q(ctx).QueryRow(ctx, `
		SELECT `+bookingColumns+` FROM bookings
		WHERE garage_id = $1 AND converted_to_type = $2 AND converted_to_id = $3::uuid`, garageID, documentType, documentID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrBookingNotFound
	}

	if err != nil {
		return nil, fmt.Errorf("find booking by document: %w", err)
	}

	return b, nil
}

// ReminderGarages lists the garages with a confirmed booking that has no
// reminder and starts within 24 hours of asOf, through the function that sees
// across garages.
func (r *PostgresRepository) ReminderGarages(ctx context.Context, asOf time.Time) ([]string, error) {
	rows, err := r.q(ctx).Query(ctx, `SELECT booking_reminder_garages($1)::text`, asOf)
	if err != nil {
		return nil, fmt.Errorf("list reminder garages: %w", err)
	}
	defer rows.Close()

	var ids []string

	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan reminder garage: %w", err)
		}

		ids = append(ids, id)
	}

	return ids, rows.Err()
}

// ListReminderCandidates returns the garage's confirmed bookings that start in
// (asOf, asOf + 24 h] and have no reminder yet, earliest first.
func (r *PostgresRepository) ListReminderCandidates(ctx context.Context, garageID string, asOf time.Time) ([]*domain.Booking, error) {
	rows, err := r.q(ctx).Query(ctx, `
		SELECT `+bookingColumns+` FROM bookings
		WHERE garage_id = $1 AND status = 'confirmed' AND reminder_sent_at IS NULL
			AND starts_at > $2 AND starts_at <= $2 + interval '24 hours'
		ORDER BY starts_at, id`, garageID, asOf)
	if err != nil {
		return nil, fmt.Errorf("list reminder candidates: %w", err)
	}
	defer rows.Close()

	var out []*domain.Booking

	for rows.Next() {
		b, err := scanBooking(rows)
		if err != nil {
			return nil, fmt.Errorf("scan booking: %w", err)
		}

		out = append(out, b)
	}

	return out, rows.Err()
}

// MarkReminded sets reminder_sent_at; only a confirmed booking with no reminder
// yet takes it.
func (r *PostgresRepository) MarkReminded(ctx context.Context, garageID, bookingID string, at time.Time) (bool, error) {
	tag, err := r.q(ctx).Exec(ctx, `
		UPDATE bookings SET reminder_sent_at = $3
		WHERE garage_id = $1 AND id = $2 AND status = 'confirmed' AND reminder_sent_at IS NULL`, garageID, bookingID, at)
	if err != nil {
		return false, fmt.Errorf("mark booking reminded: %w", err)
	}

	return tag.RowsAffected() == 1, nil
}
