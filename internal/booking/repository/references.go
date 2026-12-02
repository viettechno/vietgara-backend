package repository

import (
	"context"
	"fmt"
)

// ReferencesCustomer reports whether a booking of any status refers to the
// customer, or to one of the vehicles: a booking is a reference like a quote,
// so such a customer is deactivated and not deleted (FR-CAT-07, LLD 12.2).
func (r *PostgresRepository) ReferencesCustomer(ctx context.Context, garageID, customerID string, vehicleIDs []string) (bool, error) {
	if customerID == "" && len(vehicleIDs) == 0 {
		return false, nil
	}

	if vehicleIDs == nil {
		vehicleIDs = []string{}
	}

	var customer *string
	if customerID != "" {
		customer = &customerID
	}

	var used bool

	err := r.q(ctx).QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM bookings
			WHERE garage_id = $1 AND (customer_id = $2::uuid OR vehicle_id = ANY($3::uuid[])))`,
		garageID, customer, vehicleIDs).Scan(&used)
	if err != nil {
		return false, fmt.Errorf("find bookings of customer: %w", err)
	}

	return used, nil
}

// ReferencedVehicleIDs returns the ids among vehicleIDs that a booking of any
// status refers to.
func (r *PostgresRepository) ReferencedVehicleIDs(ctx context.Context, garageID string, vehicleIDs []string) ([]string, error) {
	if len(vehicleIDs) == 0 {
		return nil, nil
	}

	rows, err := r.q(ctx).Query(ctx, `
		SELECT DISTINCT vehicle_id::text FROM bookings WHERE garage_id = $1 AND vehicle_id = ANY($2::uuid[])`, garageID, vehicleIDs)
	if err != nil {
		return nil, fmt.Errorf("find bookings of vehicles: %w", err)
	}
	defer rows.Close()

	var ids []string

	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan booking vehicle: %w", err)
		}

		ids = append(ids, id)
	}

	return ids, rows.Err()
}

// ReferencesJob reports whether a booking of any status names the job: such a
// job is deactivated, not deleted (FR-CAT-07).
func (r *PostgresRepository) ReferencesJob(ctx context.Context, garageID, jobID string) (bool, error) {
	var used bool

	err := r.q(ctx).QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM bookings WHERE garage_id = $1 AND job_ids @> ARRAY[$2]::uuid[])`,
		garageID, jobID).Scan(&used)
	if err != nil {
		return false, fmt.Errorf("find bookings of job: %w", err)
	}

	return used, nil
}
