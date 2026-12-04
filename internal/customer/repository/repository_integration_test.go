//go:build integration

package repository_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/customer/domain"
	"github.com/viettechno/vietgara-backend/internal/customer/repository"
	"github.com/viettechno/vietgara-backend/internal/customer/usecase"
	dbpkg "github.com/viettechno/vietgara-backend/internal/platform/db"
	"github.com/viettechno/vietgara-backend/internal/platform/db/pgtest"
)

// integrationEnv holds a migrated Postgres with two garages and pools bound
// to a vietgara_app login, so the FORCE ROW LEVEL SECURITY policies apply.
type integrationEnv struct {
	txm       *dbpkg.TxManager
	customers *repository.PostgresCustomerRepository
	vehicles  *repository.PostgresVehicleRepository
	userID    string
	garageA   string
	garageB   string
}

func startIntegrationEnv(t *testing.T) *integrationEnv {
	t.Helper()

	pg := pgtest.StartMigrated(t)
	env := &integrationEnv{userID: uuid.NewString(), garageA: uuid.NewString(), garageB: uuid.NewString()}

	_, err := pg.Admin.ExecContext(t.Context(), `INSERT INTO users (id, email, full_name) VALUES ($1, 'owner@example.com', 'Owner')`, env.userID)
	require.NoError(t, err)

	_, err = pg.Admin.ExecContext(t.Context(), `INSERT INTO garages (id, user_id, name) VALUES ($1, $3, 'A'), ($2, $3, 'B')`,
		env.garageA, env.garageB, env.userID)
	require.NoError(t, err)

	pool := pg.AppPool(t)
	env.txm = dbpkg.NewTxManager(pool)
	env.customers = repository.NewPostgresCustomerRepository(pool)
	env.vehicles = repository.NewPostgresVehicleRepository(pool)

	return env
}

// inGarage runs fn in a transaction scoped to garageID, the way the
// handlers do.
func (env *integrationEnv) inGarage(t *testing.T, garageID string, fn func(ctx context.Context)) {
	t.Helper()

	require.NoError(t, env.txm.WithTransaction(t.Context(), dbpkg.GarageScope(garageID), func(ctx context.Context) error {
		fn(ctx)

		return nil
	}))
}

func newCustomer(garageID, name, phone string) *domain.Customer {
	return &domain.Customer{
		ID: uuid.NewString(), GarageID: garageID, FullName: name, Phone: &phone,
		ConsentLog: []domain.ConsentRecord{{Granted: true, RecordedAt: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)}},
	}
}

func newVehicle(c *domain.Customer, plate string) *domain.Vehicle {
	return &domain.Vehicle{ID: uuid.NewString(), GarageID: c.GarageID, CustomerID: c.ID, LicensePlate: plate}
}

//nolint:funlen // one walk-through of the repositories against a shared, seeded database
func TestCustomerAndVehicleRepositories(t *testing.T) {
	env := startIntegrationEnv(t)
	alice := newCustomer(env.garageA, "Nguyễn Thị Alice", "+84912345678")
	bob := newCustomer(env.garageA, "Tran Bob", "+84987654321")

	env.inGarage(t, env.garageA, func(ctx context.Context) {
		require.NoError(t, env.customers.Create(ctx, alice))
		require.NoError(t, env.customers.Create(ctx, bob))
		assert.False(t, alice.CreatedAt.IsZero())

		carA := newVehicle(alice, "51F-123.45")
		require.NoError(t, env.vehicles.Create(ctx, carA))
		require.NoError(t, env.vehicles.Create(ctx, newVehicle(alice, "30A-999.99")))

		got, err := env.vehicles.FindByID(ctx, env.garageA, carA.ID)
		require.NoError(t, err)
		assert.Equal(t, "Nguyễn Thị Alice", got.CustomerName)
		assert.Equal(t, "51F-123.45", got.LicensePlate)

		found, err := env.customers.FindByID(ctx, env.garageA, alice.ID)
		require.NoError(t, err)
		assert.Equal(t, 2, found.VehicleCount)
		require.Len(t, found.ConsentLog, 1)
		assert.True(t, found.ConsentLog[0].Granted)
	})

	t.Run("duplicates are rejected with domain errors", func(t *testing.T) {
		err := env.txm.WithTransaction(t.Context(), dbpkg.GarageScope(env.garageA), func(ctx context.Context) error {
			return env.customers.Create(ctx, newCustomer(env.garageA, "Copy", "+84912345678"))
		})
		require.ErrorIs(t, err, domain.ErrPhoneTaken)

		err = env.txm.WithTransaction(t.Context(), dbpkg.GarageScope(env.garageA), func(ctx context.Context) error {
			return env.vehicles.Create(ctx, newVehicle(bob, "51f 12345"))
		})
		require.ErrorIs(t, err, domain.ErrLicensePlateTaken)
	})

	t.Run("search matches name, phone digits and plates", func(t *testing.T) {
		env.inGarage(t, env.garageA, func(ctx context.Context) {
			for query, want := range map[string]string{
				"alice":        alice.ID,
				"0912 345":     alice.ID,
				"+84 912 345":  alice.ID,
				"912345":       alice.ID,
				"51F12":        alice.ID,
				"bob":          bob.ID,
				"100%_literal": "",
			} {
				list, total, err := env.customers.List(ctx, env.garageA, usecase.ListFilter{Query: query, Limit: 10})
				require.NoError(t, err)

				if want == "" {
					assert.Zero(t, total, query)

					continue
				}

				require.Equal(t, 1, total, query)
				assert.Equal(t, want, list[0].ID, query)
			}

			list, total, err := env.customers.List(ctx, env.garageA, usecase.ListFilter{Limit: 1, Offset: 1})
			require.NoError(t, err)
			assert.Equal(t, 2, total)
			require.Len(t, list, 1, "second page of one")

			vehicles, total, err := env.vehicles.List(ctx, env.garageA, usecase.VehicleFilter{
				Query: "30a.999", Limit: 10, CustomerID: alice.ID,
			})
			require.NoError(t, err)
			require.Equal(t, 1, total)
			assert.Equal(t, "30A-999.99", vehicles[0].LicensePlate)
		})
	})

	t.Run("updates persist and transfer vehicle ownership", func(t *testing.T) {
		env.inGarage(t, env.garageA, func(ctx context.Context) {
			vehicles, _, err := env.vehicles.List(ctx, env.garageA, usecase.VehicleFilter{Query: "30A", Limit: 10})
			require.NoError(t, err)
			require.Len(t, vehicles, 1)

			car := vehicles[0]
			car.CustomerID = bob.ID
			year := 2020
			car.Year = &year
			require.NoError(t, env.vehicles.Update(ctx, car))

			moved, err := env.vehicles.FindByID(ctx, env.garageA, car.ID)
			require.NoError(t, err)
			assert.Equal(t, "Tran Bob", moved.CustomerName)
			assert.Equal(t, 2020, *moved.Year)

			email := "bob@example.com"
			bob.Email = &email
			require.NoError(t, env.customers.Update(ctx, bob))

			got, err := env.customers.FindByID(ctx, env.garageA, bob.ID)
			require.NoError(t, err)
			assert.Equal(t, email, *got.Email)
			assert.Equal(t, 1, got.VehicleCount)
		})
	})

	t.Run("deactivated customers and vehicles leave lists until reactivated", func(t *testing.T) {
		env.inGarage(t, env.garageA, func(ctx context.Context) {
			ids, err := env.vehicles.IDsByCustomer(ctx, env.garageA, bob.ID)
			require.NoError(t, err)
			require.Len(t, ids, 1, "bob owns the moved 30A vehicle")

			require.NoError(t, env.customers.SetActive(ctx, env.garageA, bob.ID, false, env.userID))

			inactive, err := env.customers.FindByID(ctx, env.garageA, bob.ID)
			require.NoError(t, err)
			assert.False(t, inactive.IsActive, "an inactive customer can still be read")

			_, total, err := env.customers.List(ctx, env.garageA, usecase.ListFilter{Query: "bob", Limit: 10})
			require.NoError(t, err)
			assert.Zero(t, total, "pickers leave inactive customers out")

			_, total, err = env.customers.List(ctx, env.garageA, usecase.ListFilter{Query: "bob", Limit: 10, IncludeInactive: true})
			require.NoError(t, err)
			assert.Equal(t, 1, total)

			_, total, err = env.vehicles.List(ctx, env.garageA, usecase.VehicleFilter{Query: "30A", Limit: 10})
			require.NoError(t, err)
			assert.Zero(t, total, "an inactive customer's vehicles are left out too")

			_, total, err = env.vehicles.List(ctx, env.garageA, usecase.VehicleFilter{
				Query: "30A", Limit: 10, IncludeInactive: true,
			})
			require.NoError(t, err)
			assert.Equal(t, 1, total)

			require.NoError(t, env.customers.SetActive(ctx, env.garageA, bob.ID, true, env.userID))

			require.NoError(t, env.vehicles.SetActive(ctx, env.garageA, ids[0], false, env.userID))

			_, total, err = env.vehicles.List(ctx, env.garageA, usecase.VehicleFilter{Query: "30A", Limit: 10})
			require.NoError(t, err)
			assert.Zero(t, total, "an inactive vehicle is left out")

			require.NoError(t, env.vehicles.SetActive(ctx, env.garageA, ids[0], true, env.userID))

			_, total, err = env.vehicles.List(ctx, env.garageA, usecase.VehicleFilter{Query: "30A", Limit: 10})
			require.NoError(t, err)
			assert.Equal(t, 1, total)

			require.ErrorIs(t, env.customers.SetActive(ctx, env.garageA, uuid.NewString(), false, ""), domain.ErrCustomerNotFound)
		})
	})

	t.Run("soft delete hides the rows and frees the phone number", func(t *testing.T) {
		env.inGarage(t, env.garageA, func(ctx context.Context) {
			require.NoError(t, env.customers.SoftDelete(ctx, env.garageA, alice.ID, env.userID))
			require.NoError(t, env.vehicles.SoftDeleteByCustomer(ctx, env.garageA, alice.ID, env.userID))

			_, err := env.customers.FindByID(ctx, env.garageA, alice.ID)
			require.ErrorIs(t, err, domain.ErrCustomerNotFound)
			require.ErrorIs(t, env.customers.SoftDelete(ctx, env.garageA, alice.ID, ""), domain.ErrCustomerNotFound)

			_, total, err := env.vehicles.List(ctx, env.garageA, usecase.VehicleFilter{Query: "51F", Limit: 10})
			require.NoError(t, err)
			assert.Zero(t, total)

			require.NoError(t, env.customers.Create(ctx, newCustomer(env.garageA, "New owner of the number", "+84912345678")))
			require.NoError(t, env.vehicles.Create(ctx, newVehicle(bob, "51F-123.45")))
		})
	})

	t.Run("row-level security isolates garages", func(t *testing.T) {
		env.inGarage(t, env.garageB, func(ctx context.Context) {
			_, err := env.customers.FindByID(ctx, env.garageA, bob.ID)
			require.ErrorIs(t, err, domain.ErrCustomerNotFound)

			_, total, err := env.customers.List(ctx, env.garageA, usecase.ListFilter{Limit: 10})
			require.NoError(t, err)
			assert.Zero(t, total)
		})

		err := env.txm.WithTransaction(t.Context(), dbpkg.GarageScope(env.garageB), func(ctx context.Context) error {
			return env.customers.Create(ctx, newCustomer(env.garageA, "Intruder", "0900000000"))
		})
		require.ErrorContains(t, err, "row-level security")

		// A garage B vehicle cannot be attached to a garage A customer.
		err = env.txm.WithTransaction(t.Context(), dbpkg.GarageScope(env.garageB), func(ctx context.Context) error {
			return env.vehicles.Create(ctx, &domain.Vehicle{ID: uuid.NewString(), GarageID: env.garageB, CustomerID: bob.ID, LicensePlate: "99Z-00000"})
		})
		require.ErrorIs(t, err, domain.ErrCustomerNotFound)
	})
}

// The Customer Portal's lookup (Release 2.4) finds a
// person's customer records in every garage by e-mail, case-insensitively,
// although the caller belongs to none of those garages and RLS still hides
// the rows themselves.
func TestFindByEmailAcrossGarages(t *testing.T) {
	env := startIntegrationEnv(t)

	email := func(c *domain.Customer, address string) *domain.Customer {
		c.Email = &address

		return c
	}

	inA := email(newCustomer(env.garageA, "Binh in A", "0911111111"), "Binh@Example.com")
	inB := email(newCustomer(env.garageB, "Binh in B", "0922222222"), "binh@example.com")
	removed := email(newCustomer(env.garageB, "Old Binh", "0933333333"), "binh@example.com")
	other := email(newCustomer(env.garageA, "Someone else", "0944444444"), "other@example.com")

	env.inGarage(t, env.garageA, func(ctx context.Context) {
		require.NoError(t, env.customers.Create(ctx, inA))
		require.NoError(t, env.customers.Create(ctx, other))
	})
	env.inGarage(t, env.garageB, func(ctx context.Context) {
		// The deleted customer's address is free for the live one that follows.
		require.NoError(t, env.customers.Create(ctx, removed))
		require.NoError(t, env.customers.SoftDelete(ctx, env.garageB, removed.ID, env.userID))
		require.NoError(t, env.customers.Create(ctx, inB))
	})

	// No garage scope at all: only the SECURITY DEFINER function sees rows.
	err := env.txm.WithTransaction(t.Context(), dbpkg.UserScope(uuid.NewString()), func(ctx context.Context) error {
		refs, err := env.customers.FindByEmailAcrossGarages(ctx, "BINH@example.com")
		require.NoError(t, err)
		assert.ElementsMatch(t, []repository.CustomerRef{
			{ID: inA.ID, GarageID: env.garageA}, {ID: inB.ID, GarageID: env.garageB},
		}, refs)

		_, err = env.customers.FindByID(ctx, env.garageA, inA.ID)
		require.ErrorIs(t, err, domain.ErrCustomerNotFound, "RLS still hides the record itself")

		none, err := env.customers.FindByEmailAcrossGarages(ctx, "nobody@example.com")
		require.NoError(t, err)
		assert.Empty(t, none)

		return nil
	})
	require.NoError(t, err)
}

// TestCustomerEmailIsUniquePerGarage is the rule of Release 14.0 (FR-CUS-01): an
// e-mail, compared without case, identifies at most one live customer in a
// garage, on create and on update.
func TestCustomerEmailIsUniquePerGarage(t *testing.T) {
	env := startIntegrationEnv(t)

	withEmail := func(garageID, name, phone, email string) *domain.Customer {
		c := newCustomer(garageID, name, phone)
		c.Email = &email

		return c
	}

	an := withEmail(env.garageA, "An", "+84911000001", "an@example.test")
	binh := withEmail(env.garageA, "Binh", "+84911000002", "binh@example.test")

	create := func(garageID string, c *domain.Customer) error {
		return env.txm.WithTransaction(t.Context(), dbpkg.GarageScope(garageID), func(ctx context.Context) error {
			return env.customers.Create(ctx, c)
		})
	}

	require.NoError(t, create(env.garageA, an))
	require.NoError(t, create(env.garageA, binh))

	require.ErrorIs(t, create(env.garageA, withEmail(env.garageA, "Copy", "+84911000003", "An@Example.TEST")), domain.ErrEmailTaken,
		"the same address in another case")
	require.NoError(t, create(env.garageA, newCustomer(env.garageA, "No mail", "+84911000004")), "a customer needs no e-mail")
	require.NoError(t, create(env.garageA, newCustomer(env.garageA, "No mail either", "+84911000005")), "and several may have none")
	require.NoError(t, create(env.garageB, withEmail(env.garageB, "Elsewhere", "+84911000001", "an@example.test")), "the rule is per garage")

	taken := "AN@example.test"
	binh.Email = &taken

	err := env.txm.WithTransaction(t.Context(), dbpkg.GarageScope(env.garageA), func(ctx context.Context) error {
		return env.customers.Update(ctx, binh)
	})
	require.ErrorIs(t, err, domain.ErrEmailTaken, "an update to an address another customer has")

	same := "An@example.test"
	an.Email = &same

	env.inGarage(t, env.garageA, func(ctx context.Context) {
		require.NoError(t, env.customers.Update(ctx, an), "a customer keeps their own address, whatever its case")

		require.NoError(t, env.customers.SoftDelete(ctx, env.garageA, an.ID, env.userID))
	})

	require.NoError(t, create(env.garageA, withEmail(env.garageA, "Reuse", "+84911000006", "an@example.test")),
		"a deleted customer's address is free again")
}
