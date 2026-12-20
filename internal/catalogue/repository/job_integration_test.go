//go:build integration

package repository_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/catalogue/domain"
	"github.com/viettechno/vietgara-backend/internal/catalogue/repository"
	platformdb "github.com/viettechno/vietgara-backend/internal/platform/db"
	"github.com/viettechno/vietgara-backend/internal/platform/db/pgtest"
	"github.com/viettechno/vietgara-backend/pkg/baytype"
)

// TestAJobKeepsItsBayType: the type of bay a job needs is stored (NULL for none),
// read back, changed and cleared, and the database refuses a type that is not one
// of the five (Release 14.3).
func TestAJobKeepsItsBayType(t *testing.T) {
	t.Parallel()

	pg := pgtest.StartMigrated(t)
	owner, garage := uuid.NewString(), uuid.NewString()

	_, err := pg.Admin.ExecContext(t.Context(), `INSERT INTO users (id, email, full_name) VALUES ($1, 'owner@x.test', 'Owner')`, owner)
	require.NoError(t, err)
	_, err = pg.Admin.ExecContext(t.Context(), `INSERT INTO garages (id, user_id, name) VALUES ($1, $2, 'A')`, garage, owner)
	require.NoError(t, err)

	tx := platformdb.NewTxManager(pg.AppPool(t))
	repo := repository.NewPostgresRepository(pg.AppPool(t))

	in := func(fn func(ctx context.Context) error) error {
		return tx.WithTransaction(t.Context(), platformdb.Scope{UserID: owner, GarageID: garage}, fn)
	}

	job := &domain.Job{
		ID: uuid.NewString(), GarageID: garage, Name: "Brakes", LaborPrice: 1, DurationMinutes: 90, IsActive: true,
		BayType: baytype.Lift, CreatedBy: &owner, UpdatedBy: &owner,
	}

	require.NoError(t, in(func(ctx context.Context) error { return repo.CreateJob(ctx, job) }))

	require.NoError(t, in(func(ctx context.Context) error {
		got, err := repo.FindJob(ctx, garage, job.ID)
		require.NoError(t, err)
		assert.Equal(t, baytype.Lift, got.BayType)

		got.BayType = baytype.None
		require.NoError(t, repo.UpdateJob(ctx, got, false))

		again, err := repo.FindJob(ctx, garage, job.ID)
		require.NoError(t, err)
		assert.Equal(t, baytype.None, again.BayType, "NULL reads as none")

		return nil
	}))

	_, err = pg.Admin.ExecContext(t.Context(), `UPDATE jobs SET bay_type = 'hoist' WHERE id = $1`, job.ID)
	require.Error(t, err, "the check constraint refuses an unknown type")
}

// TestAJobIsFoundOnlyInItsOwnGarage: a job id of another garage is not found, so
// the public booking page ignores it like an unknown id (Release 14.3).
func TestAJobIsFoundOnlyInItsOwnGarage(t *testing.T) {
	t.Parallel()

	pg := pgtest.StartMigrated(t)
	owner, garage, other := uuid.NewString(), uuid.NewString(), uuid.NewString()

	_, err := pg.Admin.ExecContext(t.Context(), `INSERT INTO users (id, email, full_name) VALUES ($1, 'owner@x.test', 'Owner')`, owner)
	require.NoError(t, err)
	_, err = pg.Admin.ExecContext(t.Context(), `INSERT INTO garages (id, user_id, name) VALUES ($1, $3, 'A'), ($2, $3, 'B')`, garage, other, owner)
	require.NoError(t, err)

	tx := platformdb.NewTxManager(pg.AppPool(t))
	repo := repository.NewPostgresRepository(pg.AppPool(t))

	job := &domain.Job{
		ID: uuid.NewString(), GarageID: garage, Name: "Brakes", LaborPrice: 1, DurationMinutes: 90, IsActive: true,
		BayType: baytype.Lift, CreatedBy: &owner, UpdatedBy: &owner,
	}

	require.NoError(t, tx.WithTransaction(t.Context(), platformdb.Scope{UserID: owner, GarageID: garage}, func(ctx context.Context) error {
		return repo.CreateJob(ctx, job)
	}))

	require.NoError(t, tx.WithTransaction(t.Context(), platformdb.Scope{UserID: owner, GarageID: other}, func(ctx context.Context) error {
		_, err := repo.FindJob(ctx, other, job.ID)
		require.ErrorIs(t, err, domain.ErrJobNotFound)

		needs, err := repo.JobNeeds(ctx, other, []string{job.ID})
		require.NoError(t, err)
		assert.Empty(t, needs, "the needs of a job of another garage are not read either")

		return nil
	}))

	require.NoError(t, tx.WithTransaction(t.Context(), platformdb.Scope{UserID: owner, GarageID: garage}, func(ctx context.Context) error {
		needs, err := repo.JobNeeds(ctx, garage, []string{job.ID, uuid.NewString()})
		require.NoError(t, err)
		assert.Equal(t, []domain.JobNeed{{ID: job.ID, DurationMinutes: 90, BayType: baytype.Lift}}, needs)

		return nil
	}))
}
