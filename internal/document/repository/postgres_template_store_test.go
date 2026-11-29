package repository_test

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/document/design"
	"github.com/viettechno/vietgara-backend/internal/document/printmodel"
	"github.com/viettechno/vietgara-backend/internal/document/repository"
	"github.com/viettechno/vietgara-backend/internal/document/usecase"
	"github.com/viettechno/vietgara-backend/internal/platform/db/dbtest"
)

const templateID = "44444444-4444-4444-4444-444444444444"

var (
	draftJSON = []byte(`{"style":{},"blocks":[{"type":"title"}]}`)
	stamp     = time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
)

func templateRow() []any {
	return []any{templateID, "quote", "A4", "Mẫu", draftJSON, 2, &stamp, true, false, stamp, stamp}
}

func TestTemplateStoreList(t *testing.T) {
	t.Parallel()

	store := repository.NewPostgresTemplateStore(nil)
	tx := dbtest.New(t).
		ExpectQuery("FROM print_templates", dbtest.NewRows(templateRow()), nil).
		ExpectQuery("FROM print_templates", nil, errBoom).
		ExpectQuery("FROM print_templates", dbtest.NewRows(templateRow()).WithErr(errBoom), nil).
		ExpectQuery("FROM print_templates", dbtest.NewRows([]any{templateID}), nil).
		ExpectQuery("FROM print_templates", dbtest.NewRows([]any{templateID, "quote", "A4", "x", []byte("{"), 0, nil, false, true, stamp, stamp}), nil)
	ctx := tx.Context(t.Context())

	list, err := store.ListTemplates(ctx, garageID)
	require.NoError(t, err)
	assert.Equal(t, []usecase.PrintTemplate{{
		ID: templateID, Type: printmodel.TypeQuote, Paper: printmodel.A4, Name: "Mẫu",
		Draft:            design.Layout{Blocks: []design.Block{{Type: design.Title}}},
		PublishedVersion: 2, PublishedAt: stamp, Active: true, CreatedAt: stamp, UpdatedAt: stamp,
	}}, list)

	for range 4 {
		_, err = store.ListTemplates(ctx, garageID)
		require.Error(t, err)
	}
}

func TestTemplateStoreCreate(t *testing.T) {
	t.Parallel()

	store := repository.NewPostgresTemplateStore(nil)
	tx := dbtest.New(t).
		ExpectQueryRow("INSERT INTO print_templates", dbtest.Row(templateID)).
		WithArgs(func(args []any) {
			assert.Equal(t, []any{garageID, "quote", "A4", "Mẫu"}, args[:4])
			draft, _ := args[4].([]byte)
			assert.JSONEq(t, `{"style":{},"blocks":[{"type":"title"}]}`, string(draft))
		}).
		ExpectQueryRow("FROM print_templates", dbtest.Row(templateRow()...)).
		ExpectQueryRow("INSERT INTO print_templates", dbtest.ErrRow(dbtest.UniqueViolation("print_templates_garage_type_paper_key"))).
		ExpectQueryRow("INSERT INTO print_templates", dbtest.ErrRow(errBoom))
	ctx := tx.Context(t.Context())

	tpl := usecase.PrintTemplate{Type: printmodel.TypeQuote, Paper: printmodel.A4, Name: "Mẫu", Draft: design.Layout{Blocks: []design.Block{{Type: design.Title}}}}

	created, err := store.CreateTemplate(ctx, garageID, tpl)
	require.NoError(t, err)
	assert.Equal(t, templateID, created.ID)

	_, err = store.CreateTemplate(ctx, garageID, tpl)
	require.ErrorIs(t, err, usecase.ErrTemplateTaken)

	_, err = store.CreateTemplate(ctx, garageID, tpl)
	require.ErrorIs(t, err, errBoom)
}

func TestTemplateStoreUpdateAndReset(t *testing.T) {
	t.Parallel()

	store := repository.NewPostgresTemplateStore(nil)
	tx := dbtest.New(t).
		ExpectExec("UPDATE print_templates SET name", dbtest.Tag(1), nil).
		ExpectQueryRow("FROM print_templates", dbtest.Row(templateRow()...)).
		ExpectExec("UPDATE print_templates SET name", dbtest.Tag(0), nil).
		ExpectExec("UPDATE print_templates SET name", dbtest.Tag(0), errBoom).
		ExpectExec("SET active_version_id = NULL", dbtest.Tag(1), nil).
		ExpectQueryRow("FROM print_templates", dbtest.ErrRow(pgx.ErrNoRows)).
		ExpectExec("SET active_version_id = NULL", dbtest.Tag(0), nil).
		ExpectExec("SET active_version_id = NULL", dbtest.Tag(0), errBoom)
	ctx := tx.Context(t.Context())

	_, err := store.UpdateTemplate(ctx, garageID, templateID, "Mẫu", design.Layout{})
	require.NoError(t, err)
	_, err = store.UpdateTemplate(ctx, garageID, templateID, "Mẫu", design.Layout{})
	require.ErrorIs(t, err, usecase.ErrTemplateNotFound)
	_, err = store.UpdateTemplate(ctx, garageID, templateID, "Mẫu", design.Layout{})
	require.ErrorIs(t, err, errBoom)
	_, err = store.UpdateTemplate(ctx, garageID, "not-a-uuid", "Mẫu", design.Layout{})
	require.ErrorIs(t, err, usecase.ErrTemplateNotFound)

	_, err = store.ResetTemplate(ctx, garageID, templateID)
	require.ErrorIs(t, err, usecase.ErrTemplateNotFound, "gone by the read")
	_, err = store.ResetTemplate(ctx, garageID, templateID)
	require.ErrorIs(t, err, usecase.ErrTemplateNotFound)
	_, err = store.ResetTemplate(ctx, garageID, templateID)
	require.ErrorIs(t, err, errBoom)
	_, err = store.ResetTemplate(ctx, garageID, "x")
	require.ErrorIs(t, err, usecase.ErrTemplateNotFound)
}

func TestTemplateStorePublish(t *testing.T) {
	t.Parallel()

	store := repository.NewPostgresTemplateStore(nil)
	tx := dbtest.New(t).
		ExpectQueryRow("FOR UPDATE", dbtest.Row(true)).
		ExpectExec("INSERT INTO print_template_versions", dbtest.Tag(1), nil).
		ExpectQueryRow("FROM print_templates", dbtest.Row(templateRow()...)).
		ExpectQueryRow("FOR UPDATE", dbtest.ErrRow(pgx.ErrNoRows)).
		ExpectQueryRow("FOR UPDATE", dbtest.ErrRow(errBoom)).
		ExpectQueryRow("FOR UPDATE", dbtest.Row(true)).
		ExpectExec("INSERT INTO print_template_versions", dbtest.Tag(0), errBoom)
	ctx := tx.Context(t.Context())

	published, err := store.PublishTemplate(ctx, garageID, templateID)
	require.NoError(t, err)
	assert.Equal(t, 2, published.PublishedVersion)

	_, err = store.PublishTemplate(ctx, garageID, templateID)
	require.ErrorIs(t, err, usecase.ErrTemplateNotFound)
	_, err = store.PublishTemplate(ctx, garageID, templateID)
	require.ErrorIs(t, err, errBoom)
	_, err = store.PublishTemplate(ctx, garageID, templateID)
	require.ErrorIs(t, err, errBoom)
	_, err = store.PublishTemplate(ctx, garageID, "x")
	require.ErrorIs(t, err, usecase.ErrTemplateNotFound)
}

func TestTemplateStoreVersions(t *testing.T) {
	t.Parallel()

	store := repository.NewPostgresTemplateStore(nil)
	tx := dbtest.New(t).
		ExpectQueryRow("JOIN print_template_versions", dbtest.Row(templateID, 3, draftJSON)).
		WithArgs(func(args []any) { assert.Equal(t, []any{garageID, "quote", "K80"}, args) }).
		ExpectQueryRow("JOIN print_template_versions", dbtest.ErrRow(pgx.ErrNoRows)).
		ExpectQueryRow("JOIN print_template_versions", dbtest.ErrRow(errBoom)).
		ExpectQueryRow("FROM print_template_versions", dbtest.Row(templateID, 3, draftJSON)).
		ExpectQueryRow("FROM print_template_versions", dbtest.ErrRow(pgx.ErrNoRows)).
		ExpectQueryRow("FROM print_template_versions", dbtest.Row(templateID, 3, []byte("["))).
		ExpectQueryRow("FROM print_template_versions", dbtest.ErrRow(errBoom))
	ctx := tx.Context(t.Context())

	want := usecase.TemplateVersion{ID: templateID, Version: 3, Layout: design.Layout{Blocks: []design.Block{{Type: design.Title}}}}

	v, ok, err := store.ActiveVersion(ctx, garageID, printmodel.TypeQuote, printmodel.K80)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, want, v)

	_, ok, err = store.ActiveVersion(ctx, garageID, printmodel.TypeQuote, printmodel.K80)
	require.NoError(t, err)
	assert.False(t, ok)

	_, _, err = store.ActiveVersion(ctx, garageID, printmodel.TypeQuote, printmodel.K80)
	require.ErrorIs(t, err, errBoom)

	v, err = store.Version(ctx, garageID, templateID)
	require.NoError(t, err)
	assert.Equal(t, want, v)

	_, err = store.Version(ctx, garageID, templateID)
	require.ErrorIs(t, err, usecase.ErrTemplateNotFound)
	_, err = store.Version(ctx, garageID, templateID)
	require.Error(t, err)
	_, err = store.Version(ctx, garageID, templateID)
	require.ErrorIs(t, err, errBoom)
	_, err = store.Version(ctx, garageID, "x")
	require.ErrorIs(t, err, usecase.ErrTemplateNotFound)
}

func TestStateWithDesign(t *testing.T) {
	t.Parallel()

	store := repository.NewPostgresPrintStore(nil)
	designID := templateID
	tx := dbtest.New(t).ExpectQueryRow("FROM print_log", dbtest.Row(2, &designID, 1))

	state, err := store.State(tx.Context(t.Context()), garageID, printmodel.TypeQuote, documentID, printmodel.A4)
	require.NoError(t, err)
	assert.Equal(t, usecase.PrintState{FirstVersion: 2, FirstDesignID: templateID, Prints: 1}, state)
}

func TestTemplateStoreTemplate(t *testing.T) {
	t.Parallel()

	store := repository.NewPostgresTemplateStore(nil)
	tx := dbtest.New(t).
		ExpectQueryRow("FROM print_templates", dbtest.Row(templateRow()...)).
		ExpectQueryRow("FROM print_templates", dbtest.ErrRow(pgx.ErrNoRows))
	ctx := tx.Context(t.Context())

	tpl, err := store.Template(ctx, garageID, templateID)
	require.NoError(t, err)
	assert.Equal(t, "Mẫu", tpl.Name)

	_, err = store.Template(ctx, garageID, templateID)
	require.ErrorIs(t, err, usecase.ErrTemplateNotFound)
	_, err = store.Template(ctx, garageID, "x")
	require.ErrorIs(t, err, usecase.ErrTemplateNotFound)
}
