//go:build integration

package main

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	inventoryRepository "github.com/viettechno/vietgara-backend/internal/inventory/repository"
	inventoryUsecase "github.com/viettechno/vietgara-backend/internal/inventory/usecase"
	dbpkg "github.com/viettechno/vietgara-backend/internal/platform/db"
	"github.com/viettechno/vietgara-backend/internal/platform/db/pgtest"
	tenantRepo "github.com/viettechno/vietgara-backend/internal/tenant/repository"
)

// TestStockCountAdvisor: the platform admin's transaction, scoped to no
// garage, marks every garage of the owner and none of another owner's
// (Release 12.1), and a rolled-back plan change leaves no marker.
func TestStockCountAdvisor(t *testing.T) {
	pg := pgtest.StartMigrated(t)
	owner, other, admin := uuid.NewString(), uuid.NewString(), uuid.NewString()
	garageA, garageB, foreign := uuid.NewString(), uuid.NewString(), uuid.NewString()

	for _, u := range [][2]string{{owner, "owner@example.com"}, {other, "other@example.com"}, {admin, "admin@example.com"}} {
		_, err := pg.Admin.ExecContext(t.Context(), `INSERT INTO users (id, email, full_name) VALUES ($1, $2, 'U')`, u[0], u[1])
		require.NoError(t, err)
	}

	_, err := pg.Admin.ExecContext(t.Context(), `INSERT INTO garages (id, user_id, name, status) VALUES
		($1, $4, 'A', 'active'), ($2, $4, 'B', 'inactive'), ($3, $5, 'C', 'active')`, garageA, garageB, foreign, owner, other)
	require.NoError(t, err)

	pool := pg.AppPool(t)
	tx := dbpkg.NewTxManager(pool)
	repo := inventoryRepository.NewPostgresRepository(pool)
	advisor := stockCountAdvisor{
		garages: tenantRepo.NewPostgresAccessReader(pool), tx: tx,
		inventory: inventoryUsecase.NewInventoryUseCase(inventoryUsecase.Dependencies{Repo: repo}),
	}
	since := time.Date(2026, time.December, 2, 3, 0, 0, 0, time.UTC)

	recommendedSince := func(garageID string) *time.Time {
		t.Helper()

		var got *time.Time

		require.NoError(t, tx.WithTransaction(t.Context(), dbpkg.GarageScope(garageID), func(ctx context.Context) error {
			var err error

			got, err = repo.StockCountRecommendedSince(ctx, garageID)

			return err
		}))

		return got
	}

	t.Run("it refuses to run outside the plan change's transaction", func(t *testing.T) {
		require.ErrorIs(t, advisor.RecommendStockCount(t.Context(), owner, since), errNoPlanChangeTransaction)
		assert.Nil(t, recommendedSince(garageA))
	})

	t.Run("a failed plan change leaves nothing", func(t *testing.T) {
		err := tx.WithTransaction(t.Context(), dbpkg.UserScope(admin), func(ctx context.Context) error {
			require.NoError(t, advisor.RecommendStockCount(ctx, owner, since))

			return assert.AnError
		})
		require.ErrorIs(t, err, assert.AnError)
		assert.Nil(t, recommendedSince(garageA))
	})

	t.Run("every garage of the owner is marked", func(t *testing.T) {
		require.NoError(t, tx.WithTransaction(t.Context(), dbpkg.UserScope(admin), func(ctx context.Context) error {
			return advisor.RecommendStockCount(ctx, owner, since)
		}))

		for _, g := range []string{garageA, garageB} {
			got := recommendedSince(g)
			require.NotNil(t, got, g)
			assert.True(t, since.Equal(*got))
		}

		assert.Nil(t, recommendedSince(foreign), "another owner's garage is untouched")
	})
}
