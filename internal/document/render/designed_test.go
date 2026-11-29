package render_test

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viettechno/vietgara-backend/internal/document/design"
	"github.com/viettechno/vietgara-backend/internal/document/printmodel"
	"github.com/viettechno/vietgara-backend/internal/document/printmodel/fixture"
	"github.com/viettechno/vietgara-backend/internal/document/render"
)

// everyBlock is a layout with every block of the document type, in every
// alignment the block takes.
func everyBlock(t printmodel.DocumentType) design.Layout {
	common := []design.Block{
		{Type: design.Header, ShowLogo: true, Fields: []string{"address", "phone", "tax_code", "representative", "bank"}, Align: "right"},
		{Type: design.Title, Text: "TIÊU ĐỀ RIÊNG", Align: "left"},
		{Type: design.Divider},
		{Type: design.Spacer},
		{Type: design.Text, Text: "Dòng một\nDòng hai", Align: "center"},
		{Type: design.Text, Text: "Bên phải", Align: "right"},
	}

	if t == printmodel.TypePaymentVoucher {
		return design.Layout{Style: design.Style{FontSize: 8, MarginMM: 12, Accent: "#AA0000"}, Blocks: append(common,
			design.Block{Type: design.Info, Fields: []string{"number", "date", "payer", "payer_address", "reason", "method", "settlement"}},
			design.Block{Type: design.Amount}, design.Block{Type: design.Signatures},
		)}
	}

	return design.Layout{Style: design.Style{FontSize: 12}, Blocks: append(common,
		design.Block{Type: design.Info, Fields: []string{"number", "status", "customer", "vehicle", "bill_to"}},
		design.Block{Type: design.Items, Columns: []string{"description", "quantity", "unit_price", "line_total"}},
		design.Block{Type: design.Items, Columns: []string{"description"}},
		design.Block{Type: design.Totals}, design.Block{Type: design.Notes},
	)}
}

func TestDesigned(t *testing.T) {
	t.Parallel()

	for _, m := range fixture.All() {
		if !design.Supported(m.Type(), printmodel.A4) {
			continue
		}

		layout := everyBlock(m.Type())
		require.NoError(t, layout.Validate(m.Type()))

		for _, paper := range []printmodel.Paper{printmodel.A4, printmodel.A5, printmodel.K80, printmodel.K57} {
			tpl := render.Designed(m.Type(), paper, "id-1", 3, layout)
			assert.Equal(t, 3, tpl.Version)
			assert.Equal(t, "id-1", tpl.DesignID)

			plain, err := tpl.Render(m, false)
			require.NoError(t, err, "%s %s", m.Type(), paper)

			copied, err := tpl.Render(m, true)
			require.NoError(t, err)
			assert.NotEqual(t, plain, copied, "the copy mark changes the print")

			if paper.IsRoll() {
				assert.True(t, bytes.HasPrefix(plain, escInit), "%s %s is ESC/POS", m.Type(), paper)
				assert.True(t, bytes.HasSuffix(plain, escCut))
			} else {
				assert.True(t, bytes.HasPrefix(plain, []byte("%PDF")), "%s %s is a PDF", m.Type(), paper)
			}
		}

		_, err := render.Designed(m.Type(), printmodel.A4, "", 1, layout).Render(printmodel.RepairOrder{}, false)
		require.ErrorIs(t, err, render.ErrModelMismatch)
	}

	_, err := render.Designed(printmodel.TypeRepairOrder, printmodel.A4, "", 1, design.Layout{}).Render(printmodel.RepairOrder{}, false)
	require.ErrorIs(t, err, render.ErrModelMismatch, "a document without designed templates")
}

func TestDesignedVoided(t *testing.T) {
	t.Parallel()

	voucher := printmodel.PaymentVoucher{Number: "PT-1", Amount: 100, Voided: true, VoidReason: "Sai số tiền"}
	plain := voucher
	plain.Voided = false

	for _, layout := range []design.Layout{
		design.Default(printmodel.TypePaymentVoucher, printmodel.A4),
		{Blocks: []design.Block{{Type: design.Amount}}}, // no title: the mark goes at the end
	} {
		for _, paper := range []printmodel.Paper{printmodel.A4, printmodel.K80} {
			tpl := render.Designed(printmodel.TypePaymentVoucher, paper, "", 1, layout)

			voided, err := tpl.Render(voucher, false)
			require.NoError(t, err)

			kept, err := tpl.Render(plain, false)
			require.NoError(t, err)
			assert.NotEqual(t, kept, voided, "a voided voucher is marked, whatever the layout")
		}
	}
}

func TestPreviewRoll(t *testing.T) {
	t.Parallel()

	for _, paper := range []printmodel.Paper{printmodel.K80, printmodel.K57} {
		data, err := render.PreviewRoll(fixture.All()[0], paper, design.Default(printmodel.TypeQuote, paper))
		require.NoError(t, err)

		img, err := png.Decode(bytes.NewReader(data))
		require.NoError(t, err)
		assert.Equal(t, map[printmodel.Paper]int{printmodel.K80: 576, printmodel.K57: 384}[paper], img.Bounds().Dx())
		assert.Greater(t, img.Bounds().Dy(), 200)
	}

	_, err := render.PreviewRoll(printmodel.RepairOrder{}, printmodel.K80, design.Layout{})
	require.ErrorIs(t, err, render.ErrModelMismatch)
}

// TestDesignedHeaderLogo draws the letterhead beside a logo, under a logo too
// wide to write beside, and at the foot of a page (it moves to the next).
func TestDesignedHeaderLogo(t *testing.T) {
	t.Parallel()

	logo := func(w, h int) []byte {
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		img.Set(0, 0, color.Black)

		var buf bytes.Buffer
		require.NoError(t, png.Encode(&buf, img))

		return buf.Bytes()
	}

	spacers := make([]design.Block, 25)
	for i := range spacers {
		spacers[i] = design.Block{Type: design.Spacer}
	}

	header := design.Block{Type: design.Header, ShowLogo: true, Fields: []string{"address"}, Align: "right"}

	for _, img := range [][]byte{logo(200, 100), logo(800, 100)} {
		for _, blocks := range [][]design.Block{{header}, append(append([]design.Block{}, spacers...), header)} {
			q := printmodel.Quote{Garage: printmodel.GarageHeader{Name: "Gara An", Address: "12 Lê Lợi", Logo: img}, Number: "BG-1"}
			data, err := render.Designed(printmodel.TypeQuote, printmodel.A5, "", 1, design.Layout{Style: design.Style{FontSize: 12}, Blocks: blocks}).Render(q, false)
			require.NoError(t, err)
			assert.True(t, bytes.HasPrefix(data, []byte("%PDF")))
		}
	}
}
