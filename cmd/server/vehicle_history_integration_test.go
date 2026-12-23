//go:build integration

package main

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	billingRepository "github.com/viettechno/vietgara-backend/internal/billing/repository"
	billingUsecase "github.com/viettechno/vietgara-backend/internal/billing/usecase"
	customerRepository "github.com/viettechno/vietgara-backend/internal/customer/repository"
	customerUsecase "github.com/viettechno/vietgara-backend/internal/customer/usecase"
	identityRepo "github.com/viettechno/vietgara-backend/internal/identity/repository"
	dbpkg "github.com/viettechno/vietgara-backend/internal/platform/db"
	"github.com/viettechno/vietgara-backend/internal/platform/db/pgtest"
	quoteRepository "github.com/viettechno/vietgara-backend/internal/quote/repository"
	repairorderRepository "github.com/viettechno/vietgara-backend/internal/repairorder/repository"
	repairorderUsecase "github.com/viettechno/vietgara-backend/internal/repairorder/usecase"
)

// TestVehicleHistory reads FR-CUS-03 through the real schema: the vehicle's
// quote, repair order and the order's settlement, each with the customer it was
// made for, and nothing of another vehicle.
func TestVehicleHistory(t *testing.T) {
	pg := pgtest.StartMigrated(t)
	userID, garageID, customerID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	vehicleID, otherVehicleID := uuid.NewString(), uuid.NewString()
	orderID, otherOrderID := uuid.NewString(), uuid.NewString()

	exec := func(query string, args ...any) {
		t.Helper()

		_, err := pg.Admin.ExecContext(t.Context(), query, args...)
		require.NoError(t, err)
	}

	exec(`INSERT INTO users (id, email, full_name) VALUES ($1, 'owner@example.com', 'Owner')`, userID)
	exec(`INSERT INTO garages (id, user_id, name) VALUES ($1, $2, 'A')`, garageID, userID)
	exec(`INSERT INTO customers (id, garage_id, full_name) VALUES ($1, $2, 'Binh')`, customerID, garageID)
	exec(`INSERT INTO vehicles (id, garage_id, customer_id, license_plate) VALUES ($1, $3, $4, '51F-111.11'), ($2, $3, $4, '51F-222.22')`,
		vehicleID, otherVehicleID, garageID, customerID)
	exec(`INSERT INTO quotes (id, garage_id, customer_id, vehicle_id, customer_name, vehicle_license_plate, number, notes)
		VALUES ($1, $2, $3, $4, 'Binh', '51F-111.11', 'BG-1', '')`, uuid.NewString(), garageID, customerID, vehicleID)

	for number, order := range map[string][2]string{"LSC-1": {orderID, vehicleID}, "LSC-2": {otherOrderID, otherVehicleID}} {
		exec(`INSERT INTO repair_orders (id, garage_id, vehicle_id, customer_id, customer_name, vehicle_license_plate, number)
			VALUES ($1, $2, $3, $4, 'Binh', '51F', $5)`, order[0], garageID, order[1], customerID, number)
		exec(`INSERT INTO settlements (id, garage_id, repair_order_id, vehicle_license_plate, customer_name, number, total_amount)
			VALUES ($1, $2, $3, '51F', 'Binh', $4, 500000)`, uuid.NewString(), garageID, order[0], "QT-"+number)
	}

	pool := pg.AppPool(t)
	history := vehicleHistory{
		quotes: quoteRepository.NewPostgresRepository(pool),
		repairOrders: repairorderUsecase.NewRepairOrderUseCase(repairorderUsecase.Deps{
			RepairOrders: repairorderRepository.NewPostgresRepository(pool),
		}),
		settlements: billingRepository.NewPostgresRepository(pool),
	}

	var entries []customerUsecase.HistoryEntry

	require.NoError(t, dbpkg.NewTxManager(pool).WithTransaction(t.Context(), dbpkg.Scope{GarageID: garageID, UserID: userID},
		func(ctx context.Context) error {
			var err error

			entries, err = history.History(ctx, garageID, vehicleID)

			return err
		}))

	// The vehicle changes owner: the documents stay with who they were made
	// for, and so does the debt of the settlement.
	newOwner := uuid.NewString()
	exec(`INSERT INTO customers (id, garage_id, full_name) VALUES ($1, $2, 'Hoa')`, newOwner, garageID)
	exec(`UPDATE vehicles SET customer_id = $1 WHERE id = $2`, newOwner, vehicleID)

	var settlementID string

	require.NoError(t, pg.Admin.QueryRowContext(t.Context(),
		`SELECT id FROM settlements WHERE repair_order_id = $1`, orderID).Scan(&settlementID))

	receivables := receivableSettlements{
		billing:      billingUsecase.NewSettlementUseCase(billingUsecase.Deps{Settlements: history.settlements}),
		repairOrders: history.repairOrders,
		customers:    customerRepository.NewPostgresCustomerRepository(pool),
	}

	// Nor do the e-mails about the order follow the vehicle.
	emails := notificationCustomers{
		customers: receivables.customers, repairOrders: history.repairOrders,
		links: customerRepository.NewPostgresLinkRepository(pool), users: identityRepo.NewPostgresUserRepository(pool),
	}

	require.NoError(t, dbpkg.NewTxManager(pool).WithTransaction(t.Context(), dbpkg.Scope{GarageID: garageID, UserID: userID},
		func(ctx context.Context) error {
			// The customer still has that order, so they cannot be deleted.
			inUse, err := history.repairOrders.HasLiveForCustomer(ctx, garageID, customerID, nil)
			require.NoError(t, err)
			assert.True(t, inUse)

			recipient, err := emails.ByRepairOrder(ctx, garageID, orderID)
			require.NoError(t, err)
			assert.Equal(t, customerID, recipient.ID)

			view, err := receivables.Get(ctx, garageID, settlementID)
			require.NoError(t, err)
			assert.Equal(t, customerID, view.CustomerID)

			entries, err = history.History(ctx, garageID, vehicleID)

			return err
		}))

	found := map[string]string{}

	for _, e := range entries {
		assert.Equal(t, customerID, e.CustomerID, e.Number)

		found[e.Number] = string(e.Type) + " " + e.Status
	}

	assert.Equal(t, map[string]string{
		"BG-1": "quote draft", "LSC-1": "repair_order open", "QT-LSC-1": "settlement pending",
	}, found)
}
