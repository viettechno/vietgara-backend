package jobs_test

import (
	"bytes"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	documentv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/document/v1"

	"github.com/viettechno/vietgara-backend/testing/blackbox/client"
	"github.com/viettechno/vietgara-backend/testing/blackbox/fixture"
)

const (
	docQuote = documentv1.DocumentType_DOCUMENT_TYPE_QUOTE
	paperA4  = documentv1.PaperSize_PAPER_SIZE_A4
	paperK80 = documentv1.PaperSize_PAPER_SIZE_K80
)

// defaultLayout is the layout the garage starts from.
func defaultLayout(t *testing.T, api *client.Client, garageID string, paper documentv1.PaperSize) *documentv1.PrintLayout {
	t.Helper()

	layout, err := api.GetDefaultPrintLayout(t.Context(), garageID, docQuote, paper)
	require.NoError(t, err)
	require.NotEmpty(t, layout.GetBlocks())

	return layout
}

// footer adds a text block at the end of a layout.
func footer(layout *documentv1.PrintLayout, text string) *documentv1.PrintLayout {
	blocks := append([]*documentv1.PrintBlock{}, layout.GetBlocks()...)
	blocks = append(blocks, &documentv1.PrintBlock{Type: documentv1.PrintBlockType_PRINT_BLOCK_TYPE_TEXT, Text: text, Align: "center"})

	return &documentv1.PrintLayout{Style: layout.GetStyle(), Blocks: blocks}
}

// Scenario: E2E-DOC-017, Release 13.2, a garage designs its quote template:
// it starts from the default layout, previews it as a PDF (A4) and a PNG
// (K80), saves a draft that prints nothing, and publishes it; the quote's
// export and print then use it (FR-DOC-09, FR-DOC-03).
func TestDesignPrintTemplate(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := setup(t, "print-017")
	api, garageID := k.owner.API, k.garageID
	quote := draft(t, k, quoteLabor("Thay dầu động cơ", 250_000))

	_, builtIn, err := api.DownloadQuotePDF(ctx, garageID, quote.GetId())
	require.NoError(t, err)

	layout := footer(defaultLayout(t, api, garageID, paperA4), "Cảm ơn quý khách đã tin tưởng Gara!")
	layout.Style = &documentv1.PrintLayoutStyle{FontSize: 11, AccentColor: "#1F5FA8"}

	contentType, preview, err := api.PreviewPrintTemplate(ctx, garageID, docQuote, paperA4, layout)
	require.NoError(t, err)
	assert.Contains(t, contentType, "pdf")
	assert.Contains(t, string(preview), a4Box)

	contentType, roll, err := api.PreviewPrintTemplate(ctx, garageID, docQuote, paperK80, defaultLayout(t, api, garageID, paperK80))
	require.NoError(t, err)
	assert.Equal(t, "image/png", contentType)
	assert.True(t, bytes.HasPrefix(roll, []byte("\x89PNG")))

	tpl, err := api.CreatePrintTemplate(ctx, garageID, &documentv1.PrintTemplate{
		DocumentType: docQuote, PaperSize: paperA4, Name: "Báo giá của gara", Draft: layout,
	})
	require.NoError(t, err)
	assert.Equal(t, int32(0), tpl.GetPublishedVersion())
	assert.False(t, tpl.GetActive())
	assert.Len(t, tpl.GetDraft().GetBlocks(), len(layout.GetBlocks()))

	_, draftOnly, err := api.DownloadQuotePDF(ctx, garageID, quote.GetId())
	require.NoError(t, err)
	assert.Equal(t, pageContent(t, builtIn), pageContent(t, draftOnly), "a draft prints nothing")

	published, err := api.PublishPrintTemplate(ctx, garageID, tpl.GetId())
	require.NoError(t, err)
	assert.Equal(t, int32(1), published.GetPublishedVersion())
	assert.True(t, published.GetActive())
	assert.False(t, published.GetDraftChanged())

	_, designed, err := api.DownloadQuotePDF(ctx, garageID, quote.GetId())
	require.NoError(t, err)
	assert.NotEqual(t, pageContent(t, builtIn), pageContent(t, designed), "the export uses the published template")

	_, printed, err := api.PrintQuotePDF(ctx, garageID, quote.GetId())
	require.NoError(t, err)
	assert.Equal(t, pageContent(t, designed), pageContent(t, printed), "so does the print")

	list, err := api.ListPrintTemplates(ctx, garageID)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "Báo giá của gara", list[0].GetName())
}

// Scenario: E2E-DOC-018, Release 13.2, a document keeps the template of its
// first print: a new version or a reset changes new prints only; a reset
// brings back the built-in template; a roll template works the same way
// (FR-DOC-09).
func TestPrintTemplateVersions(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := setup(t, "print-018")
	api, garageID := k.owner.API, k.garageID
	first := draft(t, k, quoteLabor("Bảo dưỡng", 500_000))
	later := draft(t, k, quoteLabor("Rửa xe", 50_000))

	_, laterBuiltIn, err := api.DownloadQuotePDF(ctx, garageID, later.GetId())
	require.NoError(t, err)

	base := defaultLayout(t, api, garageID, paperA4)
	tpl, err := api.CreatePrintTemplate(ctx, garageID, &documentv1.PrintTemplate{
		DocumentType: docQuote, PaperSize: paperA4, Name: "Mẫu 1", Draft: footer(base, "Phiên bản 1"),
	})
	require.NoError(t, err)
	_, err = api.PublishPrintTemplate(ctx, garageID, tpl.GetId())
	require.NoError(t, err)

	_, v1, err := api.PrintQuotePDF(ctx, garageID, first.GetId())
	require.NoError(t, err)

	updated, err := api.UpdatePrintTemplate(ctx, garageID, tpl.GetId(), &documentv1.PrintTemplate{Name: "Mẫu 2", Draft: footer(base, "Phiên bản 2, dài hơn")})
	require.NoError(t, err)
	assert.True(t, updated.GetDraftChanged())

	published, err := api.PublishPrintTemplate(ctx, garageID, tpl.GetId())
	require.NoError(t, err)
	assert.Equal(t, int32(2), published.GetPublishedVersion())

	_, reprint, err := api.PrintQuotePDF(ctx, garageID, first.GetId())
	require.NoError(t, err)
	assert.Equal(t, pageContent(t, v1), pageContent(t, reprint), "the reprint keeps version 1")

	_, laterV2, err := api.DownloadQuotePDF(ctx, garageID, later.GetId())
	require.NoError(t, err)
	assert.NotEqual(t, pageContent(t, laterBuiltIn), pageContent(t, laterV2))

	reset, err := api.ResetPrintTemplate(ctx, garageID, tpl.GetId())
	require.NoError(t, err)
	assert.False(t, reset.GetActive())
	assert.Equal(t, int32(2), reset.GetPublishedVersion(), "the versions stay")

	_, again, err := api.PrintQuotePDF(ctx, garageID, first.GetId())
	require.NoError(t, err)
	assert.Equal(t, pageContent(t, v1), pageContent(t, again), "a reset does not change a printed document")

	_, laterAfterReset, err := api.DownloadQuotePDF(ctx, garageID, later.GetId())
	require.NoError(t, err)
	assert.Equal(t, pageContent(t, laterBuiltIn), pageContent(t, laterAfterReset), "new prints use the built-in template")

	// A roll: printed before the template, the quote keeps the built-in roll.
	_, rollBuiltIn, err := api.PrintQuoteEscPos(ctx, garageID, first.GetId(), paperK80)
	require.NoError(t, err)

	roll, err := api.CreatePrintTemplate(ctx, garageID, &documentv1.PrintTemplate{
		DocumentType: docQuote, PaperSize: paperK80, Name: "Cuộn K80", Draft: footer(defaultLayout(t, api, garageID, paperK80), "Hẹn gặp lại!"),
	})
	require.NoError(t, err)
	_, err = api.PublishPrintTemplate(ctx, garageID, roll.GetId())
	require.NoError(t, err)

	_, rollAgain, err := api.PrintQuoteEscPos(ctx, garageID, first.GetId(), paperK80)
	require.NoError(t, err)
	assert.Equal(t, rollBuiltIn, rollAgain, "the reprint keeps the built-in roll")

	_, rollDesigned, err := api.PrintQuoteEscPos(ctx, garageID, later.GetId(), paperK80)
	require.NoError(t, err)
	assert.True(t, bytes.HasPrefix(rollDesigned, escInit))
	assert.True(t, bytes.HasSuffix(rollDesigned, escCut))
}

// Scenario: E2E-DOC-019, Release 13.2, the templates belong to the garage: a
// member without garage.write lists them and previews a layout but cannot
// change them, another garage sees none; an invalid layout, a second template
// of a type and paper (a conflict), and a document or paper without templates are refused
// (FR-DOC-09).
func TestPrintTemplateRules(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	k := setup(t, "print-019")
	api, garageID := k.owner.API, k.garageID
	layout := defaultLayout(t, api, garageID, paperA4)

	tpl, err := api.CreatePrintTemplate(ctx, garageID, &documentv1.PrintTemplate{DocumentType: docQuote, PaperSize: paperA4, Name: "Mẫu", Draft: layout})
	require.NoError(t, err)

	_, err = api.CreatePrintTemplate(ctx, garageID, &documentv1.PrintTemplate{DocumentType: docQuote, PaperSize: paperA4, Name: "Mẫu khác", Draft: layout})
	fixture.RequireAPIError(t, err, http.StatusConflict, "")

	block := func(b *documentv1.PrintBlock) *documentv1.PrintLayout {
		return &documentv1.PrintLayout{Blocks: []*documentv1.PrintBlock{b}}
	}

	for name, bad := range map[string]*documentv1.PrintLayout{
		"no block":            {},
		"a voucher block":     block(&documentv1.PrintBlock{Type: documentv1.PrintBlockType_PRINT_BLOCK_TYPE_AMOUNT}),
		"an unknown field":    block(&documentv1.PrintBlock{Type: documentv1.PrintBlockType_PRINT_BLOCK_TYPE_INFO, Fields: []string{"password"}}),
		"a control character": block(&documentv1.PrintBlock{Type: documentv1.PrintBlockType_PRINT_BLOCK_TYPE_TEXT, Text: "a\x1b@b"}),
		"a font too large":    {Style: &documentv1.PrintLayoutStyle{FontSize: 20}, Blocks: layout.GetBlocks()},
		"a colour by name":    {Style: &documentv1.PrintLayoutStyle{AccentColor: "red"}, Blocks: layout.GetBlocks()},
	} {
		_, err = api.UpdatePrintTemplate(ctx, garageID, tpl.GetId(), &documentv1.PrintTemplate{Name: "Mẫu", Draft: bad})
		fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "VALIDATION_ERROR")

		_, _, err = api.PreviewPrintTemplate(ctx, garageID, docQuote, paperA4, bad)
		fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "VALIDATION_ERROR")
		assert.NotEmpty(t, name)
	}

	_, err = api.CreatePrintTemplate(ctx, garageID, &documentv1.PrintTemplate{
		DocumentType: documentv1.DocumentType_DOCUMENT_TYPE_REPAIR_ORDER, PaperSize: paperA4, Name: "Lệnh", Draft: layout,
	})
	fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "VALIDATION_ERROR")

	_, err = api.GetDefaultPrintLayout(ctx, garageID, docQuote, documentv1.PaperSize_PAPER_SIZE_LABEL_50X30)
	fixture.RequireAPIError(t, err, http.StatusUnprocessableEntity, "VALIDATION_ERROR")

	_, err = api.PublishPrintTemplate(ctx, garageID, "00000000-0000-0000-0000-000000000000")
	fixture.RequireAPIError(t, err, http.StatusNotFound, "")

	member := staffIn(t, k, "print-019-member", "Inventory Staff")

	seen, err := member.API.ListPrintTemplates(ctx, garageID)
	require.NoError(t, err)
	assert.Len(t, seen, 1)

	_, _, err = member.API.PreviewPrintTemplate(ctx, garageID, docQuote, paperA4, layout)
	require.NoError(t, err)

	_, err = member.API.PublishPrintTemplate(ctx, garageID, tpl.GetId())
	fixture.RequireAPIError(t, err, http.StatusForbidden, "")
	_, err = member.API.UpdatePrintTemplate(ctx, garageID, tpl.GetId(), &documentv1.PrintTemplate{Name: "x", Draft: layout})
	fixture.RequireAPIError(t, err, http.StatusForbidden, "")
	_, err = member.API.ResetPrintTemplate(ctx, garageID, tpl.GetId())
	fixture.RequireAPIError(t, err, http.StatusForbidden, "")
	_, err = member.API.CreatePrintTemplate(ctx, garageID, &documentv1.PrintTemplate{DocumentType: docQuote, PaperSize: paperK80, Name: "x", Draft: layout})
	fixture.RequireAPIError(t, err, http.StatusForbidden, "")

	stranger := fixture.NewVerifiedOwner(t, "print-019-stranger")
	_, err = stranger.API.ListPrintTemplates(ctx, garageID)
	fixture.RequireAPIError(t, err, http.StatusForbidden, "GARAGE_ACCESS_DENIED")
}
