package design_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/document/design"
	"github.com/viettechno/vietgara-backend/internal/document/printmodel"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

func TestSupported(t *testing.T) {
	t.Parallel()

	for _, paper := range []printmodel.Paper{printmodel.A4, printmodel.A5, printmodel.K80, printmodel.K57} {
		assert.True(t, design.Supported(printmodel.TypeQuote, paper))
		assert.True(t, design.Supported(printmodel.TypePaymentVoucher, paper))
	}

	assert.False(t, design.Supported(printmodel.TypeQuote, printmodel.Label5030))
	assert.False(t, design.Supported(printmodel.TypeRepairOrder, printmodel.A4))
}

func TestDefaultIsValid(t *testing.T) {
	t.Parallel()

	for _, ty := range []printmodel.DocumentType{printmodel.TypeQuote, printmodel.TypePaymentVoucher} {
		for _, paper := range []printmodel.Paper{printmodel.A4, printmodel.A5, printmodel.K80, printmodel.K57} {
			l := design.Default(ty, paper)
			require.NoError(t, l.Validate(ty), "%s %s", ty, paper)
			assert.Equal(t, !paper.IsRoll(), l.Blocks[0].ShowLogo, "a roll prints no logo")
		}
	}
}

func TestValidate(t *testing.T) {
	t.Parallel()

	ok := design.Layout{Blocks: []design.Block{{Type: design.Title}}}
	many := make([]design.Block, design.MaxBlocks+1)

	for i := range many {
		many[i] = design.Block{Type: design.Spacer}
	}

	for name, tc := range map[string]struct {
		t      printmodel.DocumentType
		layout design.Layout
		field  string
	}{
		"another document":            {printmodel.TypeRepairOrder, ok, "draft"},
		"no block":                    {printmodel.TypeQuote, design.Layout{}, "draft"},
		"too many blocks":             {printmodel.TypeQuote, design.Layout{Blocks: many}, "draft"},
		"a small font":                {printmodel.TypeQuote, design.Layout{Style: design.Style{FontSize: 7}, Blocks: ok.Blocks}, "draft"},
		"a large font":                {printmodel.TypeQuote, design.Layout{Style: design.Style{FontSize: 13}, Blocks: ok.Blocks}, "draft"},
		"a narrow margin":             {printmodel.TypeQuote, design.Layout{Style: design.Style{MarginMM: 5}, Blocks: ok.Blocks}, "draft"},
		"a wide margin":               {printmodel.TypeQuote, design.Layout{Style: design.Style{MarginMM: 30}, Blocks: ok.Blocks}, "draft"},
		"a colour by name":            {printmodel.TypeQuote, design.Layout{Style: design.Style{Accent: "red"}, Blocks: ok.Blocks}, "draft"},
		"a block of the voucher":      {printmodel.TypeQuote, layout(design.Block{Type: design.Amount}), "draft.blocks[0]"},
		"a block of the quote":        {printmodel.TypePaymentVoucher, layout(design.Block{Type: design.Items, Columns: []string{"description"}}), "draft.blocks[0]"},
		"an unknown block":            {printmodel.TypeQuote, layout(design.Block{Type: "html"}), "draft.blocks[0]"},
		"an empty text":               {printmodel.TypeQuote, layout(design.Block{Type: design.Text, Text: "  "}), "draft.blocks[0]"},
		"a long text":                 {printmodel.TypeQuote, layout(design.Block{Type: design.Text, Text: strings.Repeat("a", 501)}), "draft.blocks[0]"},
		"a control character":         {printmodel.TypeQuote, layout(design.Block{Type: design.Text, Text: "a\x1bb"}), "draft.blocks[0]"},
		"a format character":          {printmodel.TypeQuote, layout(design.Block{Type: design.Text, Text: "a\u202eb"}), "draft.blocks[0]"},
		"a title of spaces":           {printmodel.TypeQuote, layout(design.Block{Type: design.Title, Text: "   "}), "draft.blocks[0]"},
		"a text on a divider":         {printmodel.TypeQuote, layout(design.Block{Type: design.Divider, Text: "x"}), "draft.blocks[0]"},
		"a logo on a title":           {printmodel.TypeQuote, layout(design.Block{Type: design.Title, ShowLogo: true}), "draft.blocks[0]"},
		"an alignment of the totals":  {printmodel.TypeQuote, layout(design.Block{Type: design.Totals, Align: "left"}), "draft.blocks[0]"},
		"an unknown alignment":        {printmodel.TypeQuote, layout(design.Block{Type: design.Title, Align: "justify"}), "draft.blocks[0]"},
		"fields on the notes":         {printmodel.TypeQuote, layout(design.Block{Type: design.Notes, Fields: []string{"number"}}), "draft.blocks[0]"},
		"columns on the info":         {printmodel.TypeQuote, layout(design.Block{Type: design.Info, Fields: []string{"number"}, Columns: []string{"description"}}), "draft.blocks[0]"},
		"an info without fields":      {printmodel.TypeQuote, layout(design.Block{Type: design.Info}), "draft.blocks[0]"},
		"a field of the voucher":      {printmodel.TypeQuote, layout(design.Block{Type: design.Info, Fields: []string{"payer"}}), "draft.blocks[0]"},
		"a field twice":               {printmodel.TypeQuote, layout(design.Block{Type: design.Info, Fields: []string{"number", "number"}}), "draft.blocks[0]"},
		"an unknown header field":     {printmodel.TypeQuote, layout(design.Block{Type: design.Header, Fields: []string{"email"}}), "draft.blocks[0]"},
		"items without a description": {printmodel.TypeQuote, layout(design.Block{Type: design.Items, Columns: []string{"quantity"}}), "draft.blocks[0]"},
		"an unknown column":           {printmodel.TypeQuote, layout(design.Block{Type: design.Items, Columns: []string{"description", "discount"}}), "draft.blocks[0]"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := tc.layout.Validate(tc.t)

			var appErr *apperror.AppError
			require.ErrorAs(t, err, &appErr)
			assert.Equal(t, apperror.CodeInvalidArgument, appErr.Code)
			require.NotEmpty(t, appErr.Details)
			assert.Equal(t, tc.field, appErr.Details[0].Field)
		})
	}

	t.Run("a full layout", func(t *testing.T) {
		t.Parallel()

		l := design.Layout{
			Style: design.Style{FontSize: 12, MarginMM: 25, Accent: "#1f5fa8"},
			Blocks: []design.Block{
				{Type: design.Header, ShowLogo: true, Align: "right"},
				{Type: design.Title, Text: "PHIẾU BÁO GIÁ", Align: "left"},
				{Type: design.Info, Fields: []string{"number", "status", "customer", "vehicle", "bill_to"}},
				{Type: design.Items, Columns: []string{"line_total", "description"}},
				{Type: design.Totals},
				{Type: design.Notes},
				{Type: design.Divider},
				{Type: design.Spacer},
				{Type: design.Text, Text: "Dòng 1\nDòng 2", Align: "center"},
			},
		}
		require.NoError(t, l.Validate(printmodel.TypeQuote))
	})
}

func layout(b design.Block) design.Layout { return design.Layout{Blocks: []design.Block{b}} }
