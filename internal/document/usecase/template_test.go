package usecase_test

import (
	"bytes"
	"context"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/document/design"
	"github.com/viettechno/vietgara-backend/internal/document/printmodel"
	"github.com/viettechno/vietgara-backend/internal/document/usecase"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

// fakeTemplates is an in-memory usecase.TemplateStore.
type fakeTemplates struct {
	list     []usecase.PrintTemplate
	versions map[string]usecase.TemplateVersion
	// active maps a template id to its active version id.
	active map[string]string
	err    error
}

func newFakeTemplates() *fakeTemplates {
	return &fakeTemplates{versions: map[string]usecase.TemplateVersion{}, active: map[string]string{}}
}

func (f *fakeTemplates) ListTemplates(context.Context, string) ([]usecase.PrintTemplate, error) {
	return f.list, f.err
}

func (f *fakeTemplates) CreateTemplate(_ context.Context, _ string, t usecase.PrintTemplate) (usecase.PrintTemplate, error) {
	if f.err != nil {
		return usecase.PrintTemplate{}, f.err
	}

	for _, existing := range f.list {
		if existing.Type == t.Type && existing.Paper == t.Paper {
			return usecase.PrintTemplate{}, usecase.ErrTemplateTaken
		}
	}

	t.ID = "tpl-" + strconv.Itoa(len(f.list)+1)
	f.list = append(f.list, t)

	return t, nil
}

func (f *fakeTemplates) find(id string) (int, error) {
	for i, t := range f.list {
		if t.ID == id {
			return i, f.err
		}
	}

	return 0, usecase.ErrTemplateNotFound
}

func (f *fakeTemplates) Template(_ context.Context, _, id string) (usecase.PrintTemplate, error) {
	i, err := f.find(id)
	if err != nil {
		return usecase.PrintTemplate{}, err
	}

	return f.list[i], nil
}

func (f *fakeTemplates) UpdateTemplate(_ context.Context, _, id, name string, draft design.Layout) (usecase.PrintTemplate, error) {
	i, err := f.find(id)
	if err != nil {
		return usecase.PrintTemplate{}, err
	}

	f.list[i].Name, f.list[i].Draft = name, draft

	return f.list[i], nil
}

func (f *fakeTemplates) PublishTemplate(_ context.Context, _, id string) (usecase.PrintTemplate, error) {
	i, err := f.find(id)
	if err != nil {
		return usecase.PrintTemplate{}, err
	}

	f.list[i].PublishedVersion++
	f.list[i].Active = true
	v := usecase.TemplateVersion{ID: id + "-v" + strconv.Itoa(f.list[i].PublishedVersion), Version: f.list[i].PublishedVersion, Layout: f.list[i].Draft}
	f.versions[v.ID] = v
	f.active[id] = v.ID

	return f.list[i], nil
}

func (f *fakeTemplates) ResetTemplate(_ context.Context, _, id string) (usecase.PrintTemplate, error) {
	i, err := f.find(id)
	if err != nil {
		return usecase.PrintTemplate{}, err
	}

	f.list[i].Active = false
	delete(f.active, id)

	return f.list[i], nil
}

func (f *fakeTemplates) ActiveVersion(
	_ context.Context, _ string, t printmodel.DocumentType, paper printmodel.Paper,
) (usecase.TemplateVersion, bool, error) {
	if f.err != nil {
		return usecase.TemplateVersion{}, false, f.err
	}

	for _, tpl := range f.list {
		if id, ok := f.active[tpl.ID]; ok && tpl.Type == t && tpl.Paper == paper {
			return f.versions[id], true, nil
		}
	}

	return usecase.TemplateVersion{}, false, nil
}

func (f *fakeTemplates) Version(_ context.Context, _, id string) (usecase.TemplateVersion, error) {
	if f.err != nil {
		return usecase.TemplateVersion{}, f.err
	}

	v, ok := f.versions[id]
	if !ok {
		return usecase.TemplateVersion{}, usecase.ErrTemplateNotFound
	}

	return v, nil
}

func quoteTemplate(paper printmodel.Paper) usecase.PrintTemplate {
	return usecase.PrintTemplate{Type: printmodel.TypeQuote, Paper: paper, Name: "  Báo giá quầy  ", Draft: design.Default(printmodel.TypeQuote, paper)}
}

func TestTemplatesNotWired(t *testing.T) {
	t.Parallel()

	uc, _ := newUseCase(t)
	ctx := t.Context()

	_, err := uc.PrintTemplates(ctx, garageID)
	assertAppError(t, err, apperror.CodeInternal)
	_, err = uc.CreatePrintTemplate(ctx, garageID, quoteTemplate(printmodel.A4))
	assertAppError(t, err, apperror.CodeInternal)
	_, err = uc.UpdatePrintTemplate(ctx, garageID, "x", quoteTemplate(printmodel.A4))
	assertAppError(t, err, apperror.CodeInternal)
	_, err = uc.PublishPrintTemplate(ctx, garageID, "x")
	assertAppError(t, err, apperror.CodeInternal)
	_, err = uc.ResetPrintTemplate(ctx, garageID, "x")
	assertAppError(t, err, apperror.CodeInternal)
}

func TestPrintTemplateLifecycle(t *testing.T) {
	t.Parallel()

	uc, _ := newUseCase(t)
	store := newFakeTemplates()
	uc.WithTemplates(store)

	ctx := t.Context()

	created, err := uc.CreatePrintTemplate(ctx, garageID, quoteTemplate(printmodel.A4))
	require.NoError(t, err)
	assert.Equal(t, "Báo giá quầy", created.Name, "the name is trimmed")

	_, err = uc.CreatePrintTemplate(ctx, garageID, quoteTemplate(printmodel.A4))
	assertAppError(t, err, apperror.CodeAlreadyExists)

	for name, tpl := range map[string]usecase.PrintTemplate{
		"a label":             {Type: printmodel.TypeQuote, Paper: printmodel.Label5030, Name: "x", Draft: design.Default(printmodel.TypeQuote, printmodel.A4)},
		"a repair order":      {Type: printmodel.TypeRepairOrder, Paper: printmodel.A4, Name: "x", Draft: design.Default(printmodel.TypeQuote, printmodel.A4)},
		"no name":             {Type: printmodel.TypeQuote, Paper: printmodel.A5, Name: " ", Draft: design.Default(printmodel.TypeQuote, printmodel.A5)},
		"a long name":         {Type: printmodel.TypeQuote, Paper: printmodel.A5, Name: string(bytes.Repeat([]byte("a"), 61)), Draft: design.Default(printmodel.TypeQuote, printmodel.A5)},
		"an empty layout":     {Type: printmodel.TypeQuote, Paper: printmodel.A5, Name: "x"},
		"a control character": {Type: printmodel.TypeQuote, Paper: printmodel.A5, Name: "Mẫu\x07", Draft: design.Default(printmodel.TypeQuote, printmodel.A5)},
	} {
		_, err := uc.CreatePrintTemplate(ctx, garageID, tpl)
		assertAppError(t, err, apperror.CodeInvalidArgument)
		assert.NotEmpty(t, name)
	}

	changed := quoteTemplate(printmodel.A4)
	changed.Name = "Mẫu mới"
	changed.Draft.Style.Accent = "#123456"
	updated, err := uc.UpdatePrintTemplate(ctx, garageID, created.ID, changed)
	require.NoError(t, err)
	assert.Equal(t, "Mẫu mới", updated.Name)

	_, err = uc.UpdatePrintTemplate(ctx, garageID, created.ID, usecase.PrintTemplate{Name: "x"})
	assertAppError(t, err, apperror.CodeInvalidArgument)
	_, err = uc.UpdatePrintTemplate(ctx, garageID, "missing", changed)
	assertAppError(t, err, apperror.CodeNotFound)

	published, err := uc.PublishPrintTemplate(ctx, garageID, created.ID)
	require.NoError(t, err)
	assert.True(t, published.Active)

	store.list[0].Draft = design.Layout{} // saved under older rules
	_, err = uc.PublishPrintTemplate(ctx, garageID, created.ID)
	assertAppError(t, err, apperror.CodeInvalidArgument)

	store.list[0].Draft = changed.Draft

	_, err = uc.PublishPrintTemplate(ctx, garageID, "missing")
	assertAppError(t, err, apperror.CodeNotFound)

	reset, err := uc.ResetPrintTemplate(ctx, garageID, created.ID)
	require.NoError(t, err)
	assert.False(t, reset.Active)

	_, err = uc.ResetPrintTemplate(ctx, garageID, "missing")
	assertAppError(t, err, apperror.CodeNotFound)

	list, err := uc.PrintTemplates(ctx, garageID)
	require.NoError(t, err)
	assert.Len(t, list, 1)

	store.err = errBoom
	_, err = uc.PrintTemplates(ctx, garageID)
	assertAppError(t, err, apperror.CodeInternal)
	_, err = uc.CreatePrintTemplate(ctx, garageID, quoteTemplate(printmodel.K80))
	assertAppError(t, err, apperror.CodeInternal)
	_, err = uc.UpdatePrintTemplate(ctx, garageID, created.ID, changed)
	assertAppError(t, err, apperror.CodeInternal)
}

// TestPrintWithTemplate follows the versions a document prints with: the
// built-in template before a publish, the garage's version after it, the
// version of the first print on a reprint after a change or a reset.
func TestPrintWithTemplate(t *testing.T) {
	t.Parallel()

	uc, d := newUseCase(t)
	expectQuote(d)

	store := newFakeTemplates()
	uc.WithTemplates(store)

	const otherQuote = "77777777-7777-7777-7777-777777777777"

	ctx := t.Context()

	d.Quotes.EXPECT().Get(mock.Anything, garageID, otherQuote).Return(usecase.QuoteInfo{Number: "BG-2"}, nil).Maybe()

	// Printed before the garage has a template: built-in version 1.
	_, err := uc.QuotePDF(ctx, garageID, otherQuote, usecase.PrintOn(printmodel.A4))
	require.NoError(t, err)

	created, err := uc.CreatePrintTemplate(ctx, garageID, quoteTemplate(printmodel.A4))
	require.NoError(t, err)

	_, err = uc.QuotePDF(ctx, garageID, quoteID, usecase.Export())
	require.NoError(t, err, "a draft prints nothing")

	_, err = uc.PublishPrintTemplate(ctx, garageID, created.ID)
	require.NoError(t, err)

	first, err := uc.QuotePDF(ctx, garageID, quoteID, usecase.PrintOn(printmodel.A4))
	require.NoError(t, err)

	// A new version, then a reset: the quote reprints with version 1 of the
	// garage's template, the other quote with the built-in one.
	changed := quoteTemplate(printmodel.A4)
	changed.Draft.Blocks = changed.Draft.Blocks[:2]
	_, err = uc.UpdatePrintTemplate(ctx, garageID, created.ID, changed)
	require.NoError(t, err)
	_, err = uc.PublishPrintTemplate(ctx, garageID, created.ID)
	require.NoError(t, err)
	_, err = uc.ResetPrintTemplate(ctx, garageID, created.ID)
	require.NoError(t, err)

	again, err := uc.QuotePDF(ctx, garageID, quoteID, usecase.PrintOn(printmodel.A4))
	require.NoError(t, err)
	assert.Greater(t, len(again), len(first)/2, "the reprint has every block")

	_, err = uc.QuotePDF(ctx, garageID, otherQuote, usecase.PrintOn(printmodel.A4))
	require.NoError(t, err)

	// A roll has no template of the garage's: built-in.
	_, err = uc.QuoteEscPos(ctx, garageID, quoteID, printmodel.K80)
	require.NoError(t, err)

	assert.Equal(t, []printRecord{
		{Type: printmodel.TypeQuote, DocumentID: otherQuote, Paper: printmodel.A4, Version: 1},
		{Type: printmodel.TypeQuote, DocumentID: quoteID, Paper: printmodel.A4, Version: 1, DesignID: created.ID + "-v1"},
		{Type: printmodel.TypeQuote, DocumentID: quoteID, Paper: printmodel.A4, Version: 1, DesignID: created.ID + "-v1"},
		{Type: printmodel.TypeQuote, DocumentID: otherQuote, Paper: printmodel.A4, Version: 1},
		{Type: printmodel.TypeQuote, DocumentID: quoteID, Paper: printmodel.K80, Version: 1},
	}, d.Prints.log)

	t.Run("a store failure fails the print", func(t *testing.T) {
		store.err = errBoom

		_, err := uc.QuotePDF(ctx, garageID, quoteID, usecase.PrintOn(printmodel.A4))
		assertAppError(t, err, apperror.CodeInternal)

		d.Prints.log = nil // a first print reads the active version

		_, err = uc.QuotePDF(ctx, garageID, quoteID, usecase.Export())
		assertAppError(t, err, apperror.CodeInternal)
	})
}

func TestPreviewPrintTemplate(t *testing.T) {
	t.Parallel()

	uc, d := newUseCase(t)
	d.Garages.EXPECT().Get(mock.Anything, garageID).Return(defaultGarage(), nil)

	ctx := t.Context()

	pdf, contentType, err := uc.PreviewPrintTemplate(ctx, garageID, printmodel.TypeQuote, printmodel.A5, design.Default(printmodel.TypeQuote, printmodel.A5))
	require.NoError(t, err)
	assert.Equal(t, "application/pdf", contentType)
	assert.True(t, bytes.HasPrefix(pdf, []byte("%PDF")))

	img, contentType, err := uc.PreviewPrintTemplate(ctx, garageID, printmodel.TypePaymentVoucher, printmodel.K57,
		design.Default(printmodel.TypePaymentVoucher, printmodel.K57))
	require.NoError(t, err)
	assert.Equal(t, "image/png", contentType)
	assert.True(t, bytes.HasPrefix(img, []byte("\x89PNG")))

	_, _, err = uc.PreviewPrintTemplate(ctx, garageID, printmodel.TypeStockIssue, printmodel.A4, design.Layout{})
	assertAppError(t, err, apperror.CodeInvalidArgument)
	_, _, err = uc.PreviewPrintTemplate(ctx, garageID, printmodel.TypeQuote, printmodel.A4, design.Layout{})
	assertAppError(t, err, apperror.CodeInvalidArgument)
	assert.Empty(t, d.Prints.log, "a preview is not a print")
}

func TestDefaultPrintLayout(t *testing.T) {
	t.Parallel()

	l, err := usecase.DefaultPrintLayout(printmodel.TypeQuote, printmodel.K80)
	require.NoError(t, err)
	assert.Equal(t, design.Default(printmodel.TypeQuote, printmodel.K80), l)

	_, err = usecase.DefaultPrintLayout(printmodel.TypeQuote, printmodel.Label5030)
	assertAppError(t, err, apperror.CodeInvalidArgument)
}

// TestReprintNeedsTheTemplateStore: a document first printed with a garage's
// template is never reprinted with a built-in one of the same number.
func TestReprintNeedsTheTemplateStore(t *testing.T) {
	t.Parallel()

	uc, d := newUseCase(t)
	expectQuote(d)
	d.Prints.log = []printRecord{{Type: printmodel.TypeQuote, DocumentID: quoteID, Paper: printmodel.A4, Version: 1, DesignID: "v-1"}}

	_, err := uc.QuotePDF(t.Context(), garageID, quoteID, usecase.PrintOn(printmodel.A4))
	assertAppError(t, err, apperror.CodeInternal)
}
