//go:build integration

package repository_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/document/design"
	"github.com/viettechno/vietgara-backend/internal/document/printmodel"
	"github.com/viettechno/vietgara-backend/internal/document/render"
	"github.com/viettechno/vietgara-backend/internal/document/repository"
	"github.com/viettechno/vietgara-backend/internal/document/usecase"
	platformdb "github.com/viettechno/vietgara-backend/internal/platform/db"
	"github.com/viettechno/vietgara-backend/internal/platform/db/pgtest"
)

// TestTemplateStore runs the garage's templates as the RLS-bound application
// role: one per type and paper, versions numbered in order and never changed,
// the active version, a reset, and the print log naming the version.
func TestTemplateStore(t *testing.T) { //nolint:funlen // one walk-through of a template's life on shared state
	pg := pgtest.StartMigrated(t)
	ctx := t.Context()
	pool := pg.AppPool(t)
	store := repository.NewPostgresTemplateStore(pool)
	prints := repository.NewPostgresPrintStore(pool)
	txm := platformdb.NewTxManager(pool)

	userID, garageA, garageB := uuid.NewString(), uuid.NewString(), uuid.NewString()
	_, err := pg.Admin.ExecContext(ctx, `INSERT INTO users (id, email, full_name) VALUES ($1, 'owner@example.com', 'Owner')`, userID)
	require.NoError(t, err)

	for _, id := range []string{garageA, garageB} {
		_, err = pg.Admin.ExecContext(ctx, `INSERT INTO garages (id, user_id, name) VALUES ($1, $2, $3)`, id, userID, "garage-"+id[:8])
		require.NoError(t, err)
	}

	in := func(garageID string, fn func(ctx context.Context) error) error {
		t.Helper()

		return txm.WithTransaction(ctx, platformdb.Scope{GarageID: garageID, UserID: userID}, fn)
	}

	draft := design.Default(printmodel.TypeQuote, printmodel.A4)

	var tpl usecase.PrintTemplate

	require.NoError(t, in(garageA, func(ctx context.Context) error {
		var err error

		tpl, err = store.CreateTemplate(ctx, garageA, usecase.PrintTemplate{Type: printmodel.TypeQuote, Paper: printmodel.A4, Name: "Báo giá", Draft: draft})
		require.NoError(t, err)
		assert.Equal(t, 0, tpl.PublishedVersion)
		assert.False(t, tpl.Active)
		assert.True(t, tpl.DraftChanged, "never published")
		assert.Equal(t, draft, tpl.Draft)

		_, ok, err := store.ActiveVersion(ctx, garageA, printmodel.TypeQuote, printmodel.A4)
		require.NoError(t, err)
		assert.False(t, ok, "a draft prints nothing")

		return nil
	}))

	require.ErrorIs(t, in(garageA, func(ctx context.Context) error {
		_, err := store.CreateTemplate(ctx, garageA, usecase.PrintTemplate{Type: printmodel.TypeQuote, Paper: printmodel.A4, Name: "Thứ hai", Draft: draft})

		return err
	}), usecase.ErrTemplateTaken)

	var v1 usecase.TemplateVersion

	require.NoError(t, in(garageA, func(ctx context.Context) error {
		published, err := store.PublishTemplate(ctx, garageA, tpl.ID)
		require.NoError(t, err)
		assert.Equal(t, 1, published.PublishedVersion)
		assert.True(t, published.Active)
		assert.False(t, published.DraftChanged)
		assert.False(t, published.PublishedAt.IsZero())

		again, err := store.PublishTemplate(ctx, garageA, tpl.ID)
		require.NoError(t, err)
		assert.Equal(t, 1, again.PublishedVersion, "an unchanged draft makes no new version")

		var ok bool

		v1, ok, err = store.ActiveVersion(ctx, garageA, printmodel.TypeQuote, printmodel.A4)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, 1, v1.Version)
		assert.Equal(t, draft, v1.Layout)

		// A print with version 1, logged with its id.
		doc := uuid.NewString()
		require.NoError(t, prints.Record(ctx, garageA, printmodel.TypeQuote, doc, printmodel.A4,
			render.Designed(printmodel.TypeQuote, printmodel.A4, v1.ID, v1.Version, v1.Layout), false))

		state, err := prints.State(ctx, garageA, printmodel.TypeQuote, doc, printmodel.A4)
		require.NoError(t, err)
		assert.Equal(t, usecase.PrintState{FirstVersion: 1, FirstDesignID: v1.ID, Prints: 1}, state)

		changed := draft
		changed.Style.Accent = "#112233"
		updated, err := store.UpdateTemplate(ctx, garageA, tpl.ID, "Báo giá mới", changed)
		require.NoError(t, err)
		assert.True(t, updated.DraftChanged)
		assert.Equal(t, "Báo giá mới", updated.Name)

		published, err = store.PublishTemplate(ctx, garageA, tpl.ID)
		require.NoError(t, err)
		assert.Equal(t, 2, published.PublishedVersion)

		reset, err := store.ResetTemplate(ctx, garageA, tpl.ID)
		require.NoError(t, err)
		assert.False(t, reset.Active)
		assert.Equal(t, 2, reset.PublishedVersion, "the versions stay")

		_, ok, err = store.ActiveVersion(ctx, garageA, printmodel.TypeQuote, printmodel.A4)
		require.NoError(t, err)
		assert.False(t, ok)

		kept, err := store.Version(ctx, garageA, v1.ID)
		require.NoError(t, err)
		assert.Equal(t, v1, kept, "a reprint still finds version 1")

		list, err := store.ListTemplates(ctx, garageA)
		require.NoError(t, err)
		assert.Len(t, list, 1)

		return nil
	}))

	t.Run("a published version cannot be changed", func(t *testing.T) {
		_, err := pg.Admin.ExecContext(ctx, `UPDATE print_template_versions SET layout = '{}' WHERE id = $1`, v1.ID)
		require.ErrorContains(t, err, "cannot be changed")
	})

	t.Run("another garage sees nothing", func(t *testing.T) {
		require.NoError(t, in(garageB, func(ctx context.Context) error {
			list, err := store.ListTemplates(ctx, garageB)
			require.NoError(t, err)
			assert.Empty(t, list)

			_, err = store.Version(ctx, garageB, v1.ID)
			require.ErrorIs(t, err, usecase.ErrTemplateNotFound)

			_, err = store.PublishTemplate(ctx, garageB, tpl.ID)
			require.ErrorIs(t, err, usecase.ErrTemplateNotFound)

			_, err = store.UpdateTemplate(ctx, garageB, tpl.ID, "x", draft)
			require.ErrorIs(t, err, usecase.ErrTemplateNotFound)

			_, err = store.ResetTemplate(ctx, garageB, tpl.ID)
			require.ErrorIs(t, err, usecase.ErrTemplateNotFound)

			return nil
		}))

		// Its print log cannot name garage A's version.
		require.Error(t, in(garageB, func(ctx context.Context) error {
			return prints.Record(ctx, garageB, printmodel.TypeQuote, uuid.NewString(), printmodel.A4,
				render.Designed(printmodel.TypeQuote, printmodel.A4, v1.ID, 1, v1.Layout), false)
		}))
	})
}
