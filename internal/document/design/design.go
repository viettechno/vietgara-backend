// Package design is the layout of a garage's own print template (FR-DOC-09,
// Release 13.2): a style and a list of blocks over a whitelist of the print
// model's fields. It is data, never markup: the renderer draws each block
// with its own code, so a layout can only choose among what is offered.
package design

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/viettechno/vietgara-backend/internal/document/printmodel"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

// BlockType is the kind of a block.
type BlockType string

// The blocks.
const (
	Header     BlockType = "header"
	Title      BlockType = "title"
	Info       BlockType = "info"
	Items      BlockType = "items"
	Totals     BlockType = "totals"
	Amount     BlockType = "amount"
	Notes      BlockType = "notes"
	Text       BlockType = "text"
	Signatures BlockType = "signatures"
	Divider    BlockType = "divider"
	Spacer     BlockType = "spacer"
)

// The alignments of a header, title or text block.
const (
	AlignLeft   = "left"
	AlignCenter = "center"
	AlignRight  = "right"
)

// Block is one block of a layout.
type Block struct {
	Type     BlockType `json:"type"`
	Text     string    `json:"text,omitempty"`
	ShowLogo bool      `json:"showLogo,omitempty"`
	Fields   []string  `json:"fields,omitempty"`
	Columns  []string  `json:"columns,omitempty"`
	Align    string    `json:"align,omitempty"`
}

// Style is the look of a layout; zero values are the defaults.
type Style struct {
	// FontSize is the body text size in points, 8 to 12; 0 is 10.
	FontSize int `json:"fontSize,omitempty"`
	// MarginMM is the page margin of A4 and A5, 8 to 25 mm; 0 is the
	// paper's default.
	MarginMM int `json:"marginMm,omitempty"`
	// Accent is the colour of the title and the table heading, "#RRGGBB".
	Accent string `json:"accent,omitempty"`
}

// Layout is a garage's template.
type Layout struct {
	Style  Style   `json:"style"`
	Blocks []Block `json:"blocks"`
}

// The limits of a layout.
const (
	MaxBlocks    = 30
	maxTextRunes = 500
	minFontSize  = 8
	maxFontSize  = 12
	minMarginMM  = 8
	maxMarginMM  = 25
)

// The fields of a header block.
const (
	FieldAddress        = "address"
	FieldPhone          = "phone"
	FieldTaxCode        = "tax_code"
	FieldRepresentative = "representative"
	FieldBank           = "bank"
)

// The columns of an items block.
const (
	ColumnDescription = "description"
	ColumnQuantity    = "quantity"
	ColumnUnitPrice   = "unit_price"
	ColumnLineTotal   = "line_total"
)

var (
	headerFields = []string{FieldAddress, FieldPhone, FieldTaxCode, FieldRepresentative, FieldBank}
	itemColumns  = []string{ColumnDescription, ColumnQuantity, ColumnUnitPrice, ColumnLineTotal}

	// infoFields are the fields of an info block, per document type.
	infoFields = map[printmodel.DocumentType][]string{
		printmodel.TypeQuote:          {"number", "status", "customer", "vehicle", "bill_to"},
		printmodel.TypePaymentVoucher: {"number", "date", "payer", "payer_address", "reason", "method", "settlement"},
	}

	// blocks are the blocks a document type offers.
	blocks = map[printmodel.DocumentType][]BlockType{
		printmodel.TypeQuote:          {Header, Title, Info, Items, Totals, Notes, Text, Divider, Spacer},
		printmodel.TypePaymentVoucher: {Header, Title, Info, Amount, Signatures, Text, Divider, Spacer},
	}

	papers = []printmodel.Paper{printmodel.A4, printmodel.A5, printmodel.K80, printmodel.K57}

	accentColor = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)
)

// Supported reports whether a garage can design the template of a document
// type on a paper size: the quote and the payment voucher, on A4, A5, K80
// and K57.
func Supported(t printmodel.DocumentType, paper printmodel.Paper) bool {
	_, ok := blocks[t]

	return ok && slices.Contains(papers, paper)
}

// Validate checks a layout of document type t; the error is a validation
// error naming the block.
func (l Layout) Validate(t printmodel.DocumentType) error {
	allowed, ok := blocks[t]
	if !ok {
		return invalid("this document has no template of the garage's")
	}

	if err := l.Style.validate(); err != nil {
		return err
	}

	if len(l.Blocks) == 0 || len(l.Blocks) > MaxBlocks {
		return invalid("a template has 1 to 30 blocks")
	}

	for i, b := range l.Blocks {
		if !slices.Contains(allowed, b.Type) {
			return invalidBlock(i, "this document has no block "+string(b.Type))
		}

		if err := b.validate(t); err != nil {
			return invalidBlock(i, err.Error())
		}
	}

	return nil
}

func (s Style) validate() error {
	if s.FontSize != 0 && (s.FontSize < minFontSize || s.FontSize > maxFontSize) {
		return invalid("the font size is 8 to 12 points")
	}

	if s.MarginMM != 0 && (s.MarginMM < minMarginMM || s.MarginMM > maxMarginMM) {
		return invalid("the margin is 8 to 25 mm")
	}

	if s.Accent != "" && !accentColor.MatchString(s.Accent) {
		return invalid("the accent colour is #RRGGBB")
	}

	return nil
}

type blockError string

func (e blockError) Error() string { return string(e) }

func (b Block) validate(t printmodel.DocumentType) error {
	if err := checkText(b); err != nil {
		return err
	}

	if err := checkOptions(b); err != nil {
		return err
	}

	switch b.Type { //nolint:exhaustive // the others take no list
	case Header:
		return checkList(b.Fields, headerFields, false)
	case Info:
		return checkList(b.Fields, infoFields[t], true)
	case Items:
		if !slices.Contains(b.Columns, ColumnDescription) {
			return blockError("the items show the description")
		}

		return checkList(b.Columns, itemColumns, true)
	}

	return nil
}

// Invisible reports a character a text must not hold: a control or format
// character (U+200B, U+202E, U+FEFF…) or a line or paragraph separator.
func Invisible(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029'
}

// checkOptions checks that a block sets only the options of its type.
func checkOptions(b Block) error {
	if b.ShowLogo && b.Type != Header {
		return blockError("only the header shows the logo")
	}

	if b.Align != "" && (b.Type != Header && b.Type != Title && b.Type != Text ||
		!slices.Contains([]string{AlignLeft, AlignCenter, AlignRight}, b.Align)) {
		return blockError("align is left, center or right, for a header, title or text")
	}

	if len(b.Fields) > 0 && b.Type != Header && b.Type != Info || len(b.Columns) > 0 && b.Type != Items {
		return blockError("fields are for a header or info block, columns for items")
	}

	return nil
}

// checkText checks a block's text: required for text, allowed for a title,
// at most 500 characters with no control characters but new lines.
func checkText(b Block) error {
	if b.Text != "" && b.Type != Text && b.Type != Title {
		return blockError("only a title or text block has a text")
	}

	if b.Type == Text && strings.TrimSpace(b.Text) == "" {
		return blockError("a text block needs its text")
	}

	if b.Type == Title && b.Text != "" && strings.TrimSpace(b.Text) == "" {
		return blockError("a title is a text or empty, not spaces")
	}

	if utf8.RuneCountInString(b.Text) > maxTextRunes {
		return blockError("a text is at most 500 characters")
	}

	if strings.ContainsFunc(strings.ReplaceAll(b.Text, "\n", ""), Invisible) {
		return blockError("a text has no control characters")
	}

	return nil
}

// checkList checks that every entry is offered, once.
func checkList(list, offered []string, required bool) error {
	if required && len(list) == 0 {
		return blockError("choose at least one field")
	}

	seen := map[string]bool{}

	for _, v := range list {
		if !slices.Contains(offered, v) || seen[v] {
			return blockError("the field " + v + " is not offered, or listed twice")
		}

		seen[v] = true
	}

	return nil
}

func invalid(message string) error {
	return apperror.Validation("draft", apperror.IssueInvalid, message)
}

func invalidBlock(i int, message string) error {
	return apperror.Validation("draft.blocks["+strconv.Itoa(i)+"]", apperror.IssueInvalid, message)
}

// Default is a layout close to the built-in template of a document type on a
// paper size, to start from.
func Default(t printmodel.DocumentType, paper printmodel.Paper) Layout {
	roll := paper.IsRoll()
	header := Block{Type: Header, ShowLogo: !roll, Fields: []string{FieldAddress, FieldTaxCode, FieldPhone}}

	if t == printmodel.TypePaymentVoucher {
		if !roll {
			header.Fields = slices.Clone(headerFields)
		}

		return Layout{Blocks: []Block{
			header,
			{Type: Title},
			{Type: Divider},
			{Type: Info, Fields: []string{"payer", "payer_address", "reason", "method", "settlement"}},
			{Type: Divider},
			{Type: Amount},
			{Type: Signatures},
		}}
	}

	l := Layout{Blocks: []Block{
		header,
		{Type: Title},
		{Type: Info, Fields: []string{"customer", "vehicle", "bill_to", "status"}},
		{Type: Items, Columns: slices.Clone(itemColumns)},
		{Type: Totals},
		{Type: Notes},
	}}

	if roll {
		l.Blocks = append(l.Blocks, Block{Type: Text, Text: "Cảm ơn quý khách!", Align: AlignCenter})
	}

	return l
}
