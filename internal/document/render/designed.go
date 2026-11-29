package render

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"strconv"
	"strings"

	"github.com/go-pdf/fpdf"

	"github.com/viettechno/vietgara-backend/internal/document/design"
	"github.com/viettechno/vietgara-backend/internal/document/printmodel"
)

// The templates a garage designs (FR-DOC-09, Release 13.2): a layout of
// blocks, drawn by this file on a page (A4, A5) or on a roll (K80, K57), in
// Vietnamese. A published layout never changes, so a reprint with it matches
// the first print, like a built-in version.

// Designed is the template of a garage's published layout: its id and
// version, as the print log names them.
func Designed(t printmodel.DocumentType, paper printmodel.Paper, id string, version int, layout design.Layout) Template {
	return Template{
		Type: t, Paper: paper, Version: version, DesignID: id,
		render: func(m printmodel.Model, o Options) ([]byte, error) {
			if m.Type() != t {
				return nil, fmt.Errorf("%w: %s for %s", ErrModelMismatch, m.Type(), t)
			}

			v, err := viewOf(m)
			if err != nil {
				return nil, err
			}

			if paper.IsRoll() {
				c, err := drawRoll(v, layout, o)
				if err != nil {
					return nil, err
				}
				defer c.close()

				return c.receipt(), nil
			}

			return drawPage(v, layout, o)
		},
	}
}

// PreviewRoll draws a layout on a roll as a PNG image, as it would print.
func PreviewRoll(m printmodel.Model, paper printmodel.Paper, layout design.Layout) ([]byte, error) {
	v, err := viewOf(m)
	if err != nil {
		return nil, err
	}

	c, err := drawRoll(v, layout, Options{Paper: paper})
	if err != nil {
		return nil, err
	}
	defer c.close()

	var buf bytes.Buffer
	if err := png.Encode(&buf, c.img.SubImage(image.Rect(0, 0, c.width(), c.y))); err != nil {
		return nil, fmt.Errorf("encode preview: %w", err)
	}

	return buf.Bytes(), nil
}

// field is one labelled line of an info block.
type field struct{ label, value string }

// view is what a layout can print of a document.
type view struct {
	garage                        printmodel.GarageHeader
	title, number, date, subtitle string
	info                          map[string][]field
	lines                         []printmodel.DocumentLine
	total, amount                 int64
	notes, collector              string
	voided                        bool
	voidReason                    string
}

func viewOf(m printmodel.Model) (view, error) {
	switch d := m.(type) {
	case printmodel.Quote:
		return view{
			garage: d.Garage, title: "BÁO GIÁ", number: d.Number, subtitle: quoteStatusLabel(d.Status),
			info: map[string][]field{
				"number":   {{"Số", d.Number}},
				"status":   {{"Trạng thái", quoteStatusText(d.Status)}},
				"customer": {{"Khách hàng", d.CustomerName}},
				"vehicle":  {{"Biển số", d.VehiclePlate}},
				"bill_to":  {{"Đơn vị", d.BillTo.Name}, {"MST", d.BillTo.TaxID}, {labelAddress, d.BillTo.Address}},
			},
			lines: d.Lines, total: d.TotalAmount, notes: d.Notes,
		}, nil
	case printmodel.PaymentVoucher:
		return view{
			garage: d.Garage, title: "PHIẾU THU", number: d.Number, date: d.Date,
			info: map[string][]field{
				"number":        {{"Số", d.Number}},
				"date":          {{"Ngày", d.Date}},
				"payer":         {{"Người nộp tiền", d.PayerName}},
				"payer_address": {{labelAddress, d.PayerAddress}},
				"reason":        {{"Lý do nộp", d.Reason}},
				"method":        {{"Hình thức", d.Method}},
				"settlement":    {{"Kèm theo", prefixed("Quyết toán ", d.SettlementNumber)}},
			},
			amount: d.Amount, collector: d.CollectorName, voided: d.Voided, voidReason: d.VoidReason,
		}, nil
	}

	return view{}, fmt.Errorf("%w: %s has no designed template", ErrModelMismatch, m.Type())
}

// quoteStatusText is a quote's status in words.
func quoteStatusText(status string) string {
	switch status {
	case "draft":
		return "Bản nháp"
	case "sent":
		return "Chờ khách duyệt"
	case "approved":
		return "Khách đã duyệt"
	case "rejected":
		return "Khách đã từ chối"
	default:
		return status
	}
}

// headerLines are the chosen details of the letterhead.
func headerLines(g printmodel.GarageHeader, fields []string) []string {
	var out []string

	for _, f := range fields {
		var line string

		switch f {
		case design.FieldAddress:
			line = g.Address
		case design.FieldPhone:
			line = labelled("ĐT", g.Phone)
		case design.FieldTaxCode:
			line = labelled("MST", g.TaxCode)
		case design.FieldRepresentative:
			line = labelled("Người đại diện", g.Representative)
		case design.FieldBank:
			line = labelled("Ngân hàng", g.Bank)
		}

		if line != "" {
			out = append(out, line)
		}
	}

	return out
}

func infoFields(v view, fields []string) []field {
	var out []field

	for _, f := range fields {
		for _, kv := range v.info[f] {
			if kv.value != "" {
				out = append(out, kv)
			}
		}
	}

	return out
}

var columnHeadings = map[string]string{
	design.ColumnDescription: "Nội dung", design.ColumnQuantity: "SL",
	design.ColumnUnitPrice: "Đơn giá", design.ColumnLineTotal: "Thành tiền",
}

func cell(line printmodel.DocumentLine, column string) string {
	switch column {
	case design.ColumnQuantity:
		return line.Quantity
	case design.ColumnUnitPrice:
		return formatVND(line.UnitPrice)
	case design.ColumnLineTotal:
		return formatVND(line.LineTotal)
	default:
		return line.Description
	}
}

// ---- on a page ---------------------------------------------------------------

// page is a layout being drawn on A4 or A5.
type page struct {
	pdf     *fpdf.Fpdf
	lay     layout
	size    float64
	accent  [3]int
	content float64
}

func drawPage(v view, l design.Layout, o Options) ([]byte, error) {
	lay := layoutFor(o.Paper)
	if l.Style.MarginMM > 0 {
		width, _ := pageSize(o.Paper)
		lay.margin = float64(l.Style.MarginMM)
		lay.content = width - 2*lay.margin
	}

	p := &page{pdf: newPDF(lay, copyLabel(o, "BẢN SAO")), lay: lay, size: 10, content: lay.content}
	if l.Style.FontSize > 0 {
		p.size = float64(l.Style.FontSize)
	}

	p.accent = parseColor(l.Style.Accent)
	p.pdf.SetFont(fontFamily, "", p.size)

	voidShown := false

	for _, b := range l.Blocks {
		p.block(v, b)

		if b.Type == design.Title && !voidShown {
			p.void(v)

			voidShown = true
		}
	}

	if !voidShown {
		p.void(v)
	}

	return finish(p.pdf)
}

func pageSize(paper printmodel.Paper) (float64, float64) {
	if paper == printmodel.A5 {
		return 148, 210
	}

	return 210, 297
}

func parseColor(hex string) [3]int {
	if len(hex) != 7 {
		return [3]int{}
	}

	var c [3]int

	for i := range 3 {
		n, err := strconv.ParseUint(hex[1+2*i:3+2*i], 16, 8)
		if err != nil {
			return [3]int{}
		}

		c[i] = int(n)
	}

	return c
}

func alignOf(a, fallback string) string {
	switch a {
	case design.AlignCenter:
		return "C"
	case design.AlignRight:
		return "R"
	case design.AlignLeft:
		return "L"
	default:
		return fallback
	}
}

func (p *page) lineHeight() float64 { return p.size * 0.5 }

func (p *page) block(v view, b design.Block) {
	pdf := p.pdf

	switch b.Type {
	case design.Header:
		p.header(v, b)
	case design.Title:
		p.title(v, b)
	case design.Info:
		p.info(v, b)
	case design.Items:
		p.items(v, b.Columns)
	case design.Totals:
		pdf.Ln(1)
		pdf.SetFont(fontFamily, "B", p.size+1)
		pdf.CellFormat(p.content*0.6, p.lineHeight()+2, "TỔNG CỘNG", "", 0, "R", false, 0, "")
		pdf.CellFormat(p.content*0.4, p.lineHeight()+2, formatVND(v.total), "", 1, "R", false, 0, "")
		pdf.SetFont(fontFamily, "", p.size)
	case design.Amount:
		pdf.SetFont(fontFamily, "B", p.size+2)
		pdf.MultiCell(0, p.lineHeight()+2, "Số tiền: "+formatVND(v.amount), "", "L", false)
		pdf.SetFont(fontFamily, "", p.size)
		pdf.MultiCell(0, p.lineHeight()+1, "Viết bằng chữ: "+AmountInWords(v.amount), "", "L", false)
	case design.Notes:
		p.notes(v)
	case design.Text:
		pdf.MultiCell(0, p.lineHeight()+1, b.Text, "", alignOf(b.Align, "L"), false)
	case design.Signatures:
		p.signatures(v)
	case design.Divider:
		pdf.Ln(2)

		y := pdf.GetY()
		pdf.Line(p.lay.margin, y, p.lay.margin+p.content, y)
		pdf.Ln(2)
	case design.Spacer:
		pdf.Ln(p.lineHeight() + 1)
	}
}

func (p *page) info(v view, b design.Block) {
	for _, f := range infoFields(v, b.Fields) {
		p.pdf.SetFont(fontFamily, "B", p.size)
		p.pdf.CellFormat(p.lay.fieldLabel, p.lineHeight()+1, f.label+":", "", 0, "L", false, 0, "")
		p.pdf.SetFont(fontFamily, "", p.size)
		p.pdf.MultiCell(0, p.lineHeight()+1, f.value, "", "L", false)
	}
}

func (p *page) notes(v view) {
	if v.notes != "" {
		p.pdf.Ln(2)
		p.pdf.MultiCell(0, p.lineHeight()+1, "Ghi chú: "+v.notes, "", "L", false)
	}
}

// minHeaderText is the narrowest the letterhead's text is written beside the
// logo, in mm.
const minHeaderText = 40

// header draws the letterhead where the block is; the logo sits at the right
// of its first lines and the text keeps clear of it.
func (p *page) header(v view, b design.Block) {
	pdf := p.pdf
	width := 0.0 // the text's width; 0 is the whole line
	logo := b.ShowLogo && len(v.garage.Logo) > 0

	if logo {
		// The logo and the lines beside it stay on one page.
		_, pageHeight := pdf.GetPageSize()
		if _, bottom := pdf.GetAutoPageBreak(); pdf.GetY()+logoHeight > pageHeight-bottom {
			pdf.AddPage()
		}
	}

	top := pdf.GetY()

	if logo {
		if drawn := placeLogo(pdf, v.garage.Logo, p.lay.margin+p.content, top); drawn > 0 {
			width = p.content - drawn - 4
			if width < minHeaderText {
				// A logo too wide to write beside: the text goes under it.
				width = 0

				pdf.SetY(top + logoHeight + 2)
			}
		}
	}

	a := alignOf(b.Align, "L")

	pdf.SetFont(fontFamily, "B", p.size+6)
	pdf.MultiCell(width, p.lineHeight()+3, v.garage.Name, "", a, false)
	pdf.SetFont(fontFamily, "", p.size)

	for _, line := range headerLines(v.garage, b.Fields) {
		pdf.MultiCell(width, p.lineHeight(), line, "", a, false)
	}

	if width > 0 && pdf.GetY() < top+logoHeight {
		pdf.SetY(top + logoHeight)
	}

	pdf.Ln(2)
}

func (p *page) title(v view, b design.Block) {
	pdf := p.pdf
	a := alignOf(b.Align, "C")

	pdf.Ln(2)
	pdf.SetTextColor(p.accent[0], p.accent[1], p.accent[2])
	pdf.SetFont(fontFamily, "B", p.size+6)
	pdf.MultiCell(0, p.lineHeight()+3, titleOf(v, b), "", a, false)
	pdf.SetTextColor(0, 0, 0)
	pdf.SetFont(fontFamily, "", p.size)
	pdf.MultiCell(0, p.lineHeight(), subtitleOf(v), "", a, false)

	if v.subtitle != "" {
		pdf.MultiCell(0, p.lineHeight(), v.subtitle, "", a, false)
	}

	pdf.Ln(2)
}

// titleOf is the title a block prints: its own text, or the document's.
func titleOf(v view, b design.Block) string {
	if b.Text != "" {
		return b.Text
	}

	return v.title
}

// subtitleOf is the number, and the date of a voucher.
func subtitleOf(v view) string {
	sub := "Số: " + v.number
	if v.date != "" {
		sub += " - Ngày " + v.date
	}

	return sub
}

// items draws the line table with the chosen columns: the description
// takes what the others leave.
func (p *page) items(v view, columns []string) {
	pdf := p.pdf
	widths := make([]float64, len(columns))
	rest := p.content

	for i, c := range columns {
		switch c {
		case design.ColumnQuantity:
			widths[i] = p.content * 0.12
		case design.ColumnUnitPrice, design.ColumnLineTotal:
			widths[i] = p.content * 0.22
		}

		rest -= widths[i]
	}

	for i, c := range columns {
		if c == design.ColumnDescription {
			widths[i] = rest
		}
	}

	h := p.lineHeight() + 2
	headings := make([]string, len(columns))

	for i, c := range columns {
		headings[i] = columnHeadings[c]
	}

	pdf.Ln(2)
	pdf.SetFont(fontFamily, "B", p.size)
	pdf.SetFillColor(240, 240, 240)
	pdf.SetTextColor(p.accent[0], p.accent[1], p.accent[2])
	p.tableRow(headings, columns, widths, h, true)
	pdf.SetTextColor(0, 0, 0)
	pdf.SetFont(fontFamily, "", p.size)

	for _, line := range v.lines {
		texts := make([]string, len(columns))
		for i, c := range columns {
			texts[i] = cell(line, c)
		}

		p.tableRow(texts, columns, widths, h, false)
	}
}

// tableRow draws one row of the table, each cell wrapped to its width and the
// row as tall as its tallest cell; a row that does not fit goes to the next
// page. The description is aligned left, the figures right.
func (p *page) tableRow(texts, columns []string, widths []float64, h float64, heading bool) {
	pdf := p.pdf
	rows := 1

	for i, text := range texts {
		rows = max(rows, len(pdf.SplitText(text, widths[i]-2*pdf.GetCellMargin())))
	}

	rowHeight := h * float64(rows)
	_, pageHeight := pdf.GetPageSize()
	_, bottom := pdf.GetAutoPageBreak()

	if pdf.GetY()+rowHeight > pageHeight-bottom {
		pdf.AddPage()
	}

	style := "D"
	if heading {
		style = "FD"
	}

	x, y := pdf.GetXY()

	for i, text := range texts {
		a := "R"
		if heading || columns[i] == design.ColumnDescription {
			a = "L"
		}

		pdf.Rect(x, y, widths[i], rowHeight, style)
		pdf.SetXY(x, y)
		pdf.MultiCell(widths[i], h, text, "", a, false)

		x += widths[i]
	}

	pdf.SetXY(p.lay.margin, y+rowHeight)
}

func (p *page) signatures(v view) {
	pdf := p.pdf
	half := p.content / 2

	pdf.Ln(8)
	pdf.SetFont(fontFamily, "B", p.size)
	pdf.CellFormat(half, p.lineHeight(), "Người nộp tiền", "", 0, "C", false, 0, "")
	pdf.CellFormat(half, p.lineHeight(), "Người thu tiền", "", 1, "C", false, 0, "")
	pdf.SetFont(fontFamily, "", p.size-1)
	pdf.CellFormat(half, p.lineHeight(), "(Ký, họ tên)", "", 0, "C", false, 0, "")
	pdf.CellFormat(half, p.lineHeight(), "(Ký, họ tên)", "", 1, "C", false, 0, "")
	pdf.Ln(18)
	pdf.SetFont(fontFamily, "", p.size)
	pdf.CellFormat(half, p.lineHeight(), "", "", 0, "C", false, 0, "")
	pdf.CellFormat(half, p.lineHeight(), v.collector, "", 1, "C", false, 0, "")
}

// void marks a voided voucher, whatever the layout: it cannot be designed
// away.
func (p *page) void(v view) {
	if !v.voided {
		return
	}

	p.pdf.SetFont(fontFamily, "B", p.size+2)
	p.pdf.SetTextColor(180, 0, 0)
	p.pdf.MultiCell(0, p.lineHeight()+2, "ĐÃ HỦY", "", "C", false)
	p.pdf.SetFont(fontFamily, "", p.size)
	p.pdf.MultiCell(0, p.lineHeight(), "Lý do hủy: "+v.voidReason, "", "C", false)
	p.pdf.SetTextColor(0, 0, 0)
}

// ---- on a roll ---------------------------------------------------------------

func canvasAlign(a string, fallback align) align {
	switch a {
	case design.AlignCenter:
		return alignCenter
	case design.AlignRight:
		return alignRight
	case design.AlignLeft:
		return alignLeft
	default:
		return fallback
	}
}

func drawRoll(v view, l design.Layout, o Options) (*canvas, error) {
	c, err := newCanvas(dotsWide(o.Paper))
	if err != nil {
		return nil, err
	}

	body := sizeBody
	if l.Style.FontSize > 0 && l.Style.FontSize <= 9 {
		body = sizeSmall
	}

	if err := drawRollBlocks(c, v, l, o, body); err != nil {
		c.close()

		return nil, err
	}

	c.feed(48)

	return c, nil
}

func drawRollBlocks(c *canvas, v view, l design.Layout, o Options, body int) error {
	if o.Copy {
		if err := c.box("BẢN SAO"); err != nil {
			return err
		}
	}

	voidShown := false

	for _, b := range l.Blocks {
		if err := rollBlock(c, v, b, body); err != nil {
			return err
		}

		if b.Type == design.Title && !voidShown {
			if err := rollVoid(c, v); err != nil {
				return err
			}

			voidShown = true
		}
	}

	if !voidShown {
		return rollVoid(c, v)
	}

	return nil
}

func rollVoid(c *canvas, v view) error {
	if !v.voided {
		return nil
	}

	if err := c.text("ĐÃ HỦY", sizeLarge, true, alignCenter); err != nil {
		return err
	}

	return c.field("Lý do hủy", v.voidReason)
}

func rollBlock(c *canvas, v view, b design.Block, body int) error {
	switch b.Type {
	case design.Header:
		return rollHeader(c, v, b)
	case design.Title:
		return rollTitle(c, v, b, body)
	case design.Info:
		return rollInfo(c, v, b, body)
	case design.Items:
		return rollItems(c, v, b.Columns, body)
	case design.Totals:
		return amount(c, "TỔNG CỘNG", v.total)
	case design.Amount:
		return rollAmount(c, v, body)
	case design.Notes:
		return rollNotes(c, v, body)
	case design.Text:
		return c.text(b.Text, body, false, canvasAlign(b.Align, alignLeft))
	case design.Signatures:
		return rollSignatures(c, v, body)
	case design.Divider:
		c.rule()
	case design.Spacer:
		c.feed(body)
	}

	return nil
}

func rollInfo(c *canvas, v view, b design.Block, body int) error {
	for _, f := range infoFields(v, b.Fields) {
		if err := c.text(f.label+": "+f.value, body, false, alignLeft); err != nil {
			return err
		}
	}

	return nil
}

func rollAmount(c *canvas, v view, body int) error {
	if err := amount(c, "SỐ TIỀN", v.amount); err != nil {
		return err
	}

	return c.text("Bằng chữ: "+AmountInWords(v.amount), body, false, alignLeft)
}

func rollNotes(c *canvas, v view, body int) error {
	if v.notes == "" {
		return nil
	}

	return c.text("Ghi chú: "+v.notes, body, false, alignLeft)
}

func rollHeader(c *canvas, v view, b design.Block) error {
	a := canvasAlign(b.Align, alignCenter)
	if err := c.text(v.garage.Name, sizeLarge, true, a); err != nil {
		return err
	}

	for _, line := range headerLines(v.garage, b.Fields) {
		if err := c.text(line, sizeSmall, false, a); err != nil {
			return err
		}
	}

	return nil
}

func rollTitle(c *canvas, v view, b design.Block, body int) error {
	a := canvasAlign(b.Align, alignCenter)
	if err := c.text(titleOf(v, b), sizeTitle, true, a); err != nil {
		return err
	}

	if err := c.text(subtitleOf(v), body, false, a); err != nil {
		return err
	}

	if v.subtitle != "" {
		return c.text(v.subtitle, body, true, a)
	}

	return nil
}

func rollSignatures(c *canvas, v view, body int) error {
	c.feed(24)

	if err := c.pair("Người nộp tiền", "Người thu tiền", body, true); err != nil {
		return err
	}

	if err := c.pair("(Ký, họ tên)", "(Ký, họ tên)", sizeSmall, false); err != nil {
		return err
	}

	c.feed(96)

	return c.text(v.collector, body, false, alignRight)
}

// rollItems draws each line: its description, then the other columns on a
// line, the line total to the right.
func rollItems(c *canvas, v view, columns []string, body int) error {
	for _, line := range v.lines {
		if err := c.text(line.Description, body, true, alignLeft); err != nil {
			return err
		}

		var parts []string

		right := ""

		for _, col := range columns {
			switch col {
			case design.ColumnQuantity:
				parts = append(parts, line.Quantity)
			case design.ColumnUnitPrice:
				parts = append(parts, formatVND(line.UnitPrice))
			case design.ColumnLineTotal:
				right = formatVND(line.LineTotal)
			}
		}

		left := strings.Join(parts, " x ")

		if left != "" || right != "" {
			if err := c.pair(left, right, body, false); err != nil {
				return err
			}
		}

		c.feed(4)
	}

	return nil
}
