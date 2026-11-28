package usecase

import (
	"context"
	"errors"

	"github.com/viettechno/vietgara-backend/internal/document/printmodel"
	"github.com/viettechno/vietgara-backend/internal/document/render"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
	"github.com/viettechno/vietgara-backend/pkg/issuer"
)

// errTemplateGone means the registry lost a template that a print log row
// names: a released version was removed from the code.
var errTemplateGone = errors.New("document: no template for the document type, paper size and version")

// PrintSetting is a garage's choice for one document type (FR-DOC-04).
type PrintSetting struct {
	Paper    printmodel.Paper
	CopyMark bool
}

// DefaultPrintSetting is what a garage that never chose prints: A4, and no
// copy mark.
var DefaultPrintSetting = PrintSetting{Paper: printmodel.A4}

// PrintState is what the print log says about one document on one paper size.
type PrintState struct {
	// FirstVersion is the template version of the first print on that paper
	// size, or 0 when the document was never printed on it.
	FirstVersion int
	// FirstDesignID is the garage's template version that first print used
	// (Release 13.2), "" for a built-in template.
	FirstDesignID string
	// Prints is the number of times the document was printed, on any paper.
	Prints int
}

// PrintStore keeps the print settings and the print log; implemented by
// repository.PostgresPrintStore. Every call runs in the transaction of the
// request, bound to its garage.
type PrintStore interface {
	// Settings returns the garage's settings; a type it never changed is
	// absent.
	Settings(ctx context.Context, garageID string) (map[printmodel.DocumentType]PrintSetting, error)
	SaveSetting(ctx context.Context, garageID string, t printmodel.DocumentType, s PrintSetting) error
	// Lock holds off the other prints of the document until the transaction
	// ends, so that the State read and the Record write that follow are one
	// step: two prints at once give one first print and one reprint. It needs
	// the default READ COMMITTED isolation, under which the second print sees
	// the first one's committed row when its lock is granted.
	Lock(ctx context.Context, garageID string, t printmodel.DocumentType, documentID string) error
	State(ctx context.Context, garageID string, t printmodel.DocumentType, documentID string, paper printmodel.Paper) (PrintState, error)
	// Record adds one row to the print log, naming the template it printed
	// with.
	Record(ctx context.Context, garageID string, t printmodel.DocumentType, documentID string, paper printmodel.Paper, tpl render.Template, copyMark bool) error
}

// PrintSettingInfo is a setting with the sizes its document type offers.
type PrintSettingInfo struct {
	Type      printmodel.DocumentType
	Paper     printmodel.Paper
	CopyMark  bool
	Available []printmodel.Paper
}

// PrintSettings returns the garage's setting for every printable document,
// defaults filled in.
func (uc *DocumentUseCase) PrintSettings(ctx context.Context, garageID string) ([]PrintSettingInfo, error) {
	chosen, err := uc.Prints.Settings(ctx, garageID)
	if err != nil {
		return nil, apperror.Internal("read print settings", err)
	}

	infos := make([]PrintSettingInfo, 0, len(printmodel.Types()))

	for _, t := range printmodel.Types() {
		setting := effective(chosen, t)

		infos = append(infos, PrintSettingInfo{Type: t, Paper: setting.Paper, CopyMark: setting.CopyMark, Available: render.Papers(t)})
	}

	return infos, nil
}

// UpdatePrintSetting sets the paper size and the copy mark of a document
// type. A size the type has no template for is refused.
func (uc *DocumentUseCase) UpdatePrintSetting(
	ctx context.Context, garageID string, t printmodel.DocumentType, paper printmodel.Paper, copyMark bool,
) (PrintSettingInfo, error) {
	if !t.Valid() {
		return PrintSettingInfo{}, apperror.Validation("documentType", apperror.IssueInvalid, "document type is invalid")
	}

	if _, ok := render.Latest(t, paper); !ok || !paper.IsPDF() {
		return PrintSettingInfo{}, apperror.Validation("paperSize", apperror.IssueInvalid, "this document cannot be printed on that paper size")
	}

	if err := uc.Prints.SaveSetting(ctx, garageID, t, PrintSetting{Paper: paper, CopyMark: copyMark}); err != nil {
		return PrintSettingInfo{}, apperror.Internal("save print setting", err)
	}

	return PrintSettingInfo{Type: t, Paper: paper, CopyMark: copyMark, Available: render.Papers(t)}, nil
}

// effective is the setting a document type prints with: the garage's choice,
// or the default when it has none or when its size has no template any more.
func effective(chosen map[printmodel.DocumentType]PrintSetting, t printmodel.DocumentType) PrintSetting {
	setting, ok := chosen[t]
	if !ok {
		return DefaultPrintSetting
	}

	if _, offered := render.Latest(t, setting.Paper); !offered || !setting.Paper.IsPDF() {
		setting.Paper = DefaultPrintSetting.Paper
	}

	return setting
}

// pdf renders model m of document documentID the way the garage prints it
// (FR-DOC-04): on the paper size it chose, with the template version of the
// document's first print, so a reprint matches it. Output says whether it is
// an Export() or a print, PrintOn(paper) (FR-DOC-05): a reprint carries the
// copy mark if the garage wants one, and the print is logged; an export is
// not. A print may name the page size of its printer (Release 13.0), which
// replaces the garage's setting and is refused unless that size has a PDF
// template.
func (uc *DocumentUseCase) pdf(ctx context.Context, garageID, documentID string, m printmodel.Model, out Output) ([]byte, error) {
	if out.Paper != "" {
		// The page size of the printer (Release 13.0): its own template, or
		// a refusal; a document is never scaled to another size.
		if _, ok := render.Latest(m.Type(), out.Paper); !ok || !out.Paper.IsPDF() {
			return nil, apperror.Validation("paperSize", apperror.IssueInvalid, "this document cannot be printed on that paper size")
		}
	}

	return uc.output(ctx, garageID, documentID, m, out.Paper, out.Printed)
}

// Output is how a PDF is rendered: an export, or a print, on the paper size
// of the printer or, when Paper is empty, on the garage's print setting.
type Output struct {
	Printed bool
	Paper   printmodel.Paper
}

// Export is a download: the garage's paper size, no copy mark, no log.
func Export() Output { return Output{} }

// PrintOn is a print on paper, A4 or A5 ("" for the garage's setting).
func PrintOn(paper printmodel.Paper) Output { return Output{Printed: true, Paper: paper} }

// roll prints model m of document documentID on a thermal roll (FR-DOC-06,
// Release 13.0) as ESC/POS, with the rules of a PDF print: the version of the
// document's first print on that roll, the copy mark of a reprint on any
// paper when the garage wants one, and a print log row.
func (uc *DocumentUseCase) roll(ctx context.Context, garageID, documentID string, m printmodel.Model, paper printmodel.Paper) ([]byte, error) {
	if _, ok := render.Latest(m.Type(), paper); !ok || !paper.IsRoll() {
		return nil, apperror.Validation("paperSize", apperror.IssueInvalid, "this document cannot be printed on that roll")
	}

	return uc.output(ctx, garageID, documentID, m, paper, true)
}

// output renders model m on paper, or on the garage's paper setting when
// paper is empty; see pdf.
func (uc *DocumentUseCase) output(
	ctx context.Context, garageID, documentID string, m printmodel.Model, paper printmodel.Paper, printed bool,
) ([]byte, error) {
	t := m.Type()

	chosen, err := uc.Prints.Settings(ctx, garageID)
	if err != nil {
		return nil, apperror.Internal("read print settings", err)
	}

	setting := effective(chosen, t)
	if paper != "" {
		setting.Paper = paper
	}

	if printed {
		if err := uc.Prints.Lock(ctx, garageID, t, documentID); err != nil {
			return nil, apperror.Internal("lock print", err)
		}
	}

	state, err := uc.Prints.State(ctx, garageID, t, documentID, setting.Paper)
	if err != nil {
		return nil, apperror.Internal("read print state", err)
	}

	tpl, err := uc.templateFor(ctx, garageID, t, setting.Paper, state)
	if err != nil {
		return nil, err
	}

	copyMark := printed && setting.CopyMark && state.Prints > 0

	data, err := tpl.Render(m, copyMark)
	if err != nil {
		return nil, apperror.Internal("render "+string(t)+" "+string(setting.Paper), err)
	}

	if printed {
		if err := uc.Prints.Record(ctx, garageID, t, documentID, setting.Paper, tpl, copyMark); err != nil {
			return nil, apperror.Internal("log print", err)
		}
	}

	return data, nil
}

// templateFor returns the template a document is printed with: the garage's
// template of its first print or, for a first print, the garage's active one
// (Release 13.2); else the built-in version of its first print, or the newest
// one when it was never printed.
func (uc *DocumentUseCase) templateFor(
	ctx context.Context, garageID string, t printmodel.DocumentType, paper printmodel.Paper, state PrintState,
) (render.Template, error) {
	tpl, designed, err := uc.designedTemplate(ctx, garageID, t, paper, state)
	if err != nil || designed {
		return tpl, err
	}

	return builtInTemplate(t, paper, state.FirstVersion)
}

// builtInTemplate returns the built-in template of a document: the version
// of its first print, or the newest one when it was never printed.
func builtInTemplate(t printmodel.DocumentType, paper printmodel.Paper, firstVersion int) (render.Template, error) {
	if firstVersion > 0 {
		if tpl, ok := render.Lookup(t, paper, firstVersion); ok {
			return tpl, nil
		}

		return render.Template{}, apperror.Internal("find template", errTemplateGone)
	}

	tpl, ok := render.Latest(t, paper)
	if !ok {
		return render.Template{}, apperror.Internal("find template", errTemplateGone)
	}

	return tpl, nil
}

// QuotePDF renders a quote as a PDF (FR-DOC-01), or prints it (FR-DOC-05).
func (uc *DocumentUseCase) QuotePDF(ctx context.Context, garageID, quoteID string, out Output) ([]byte, error) {
	m, err := uc.quoteModel(ctx, garageID, quoteID)
	if err != nil {
		return nil, err
	}

	return uc.pdf(ctx, garageID, quoteID, m, out)
}

// QuoteEscPos prints a quote on a K80 or K57 roll (FR-DOC-06).
func (uc *DocumentUseCase) QuoteEscPos(ctx context.Context, garageID, quoteID string, paper printmodel.Paper) ([]byte, error) {
	m, err := uc.quoteModel(ctx, garageID, quoteID)
	if err != nil {
		return nil, err
	}

	return uc.roll(ctx, garageID, quoteID, m, paper)
}

func (uc *DocumentUseCase) quoteModel(ctx context.Context, garageID, quoteID string) (printmodel.Quote, error) {
	quote, err := uc.Quotes.Get(ctx, garageID, quoteID)
	if err != nil {
		return printmodel.Quote{}, toAppError("print quote", err)
	}

	garage, err := uc.letterhead(ctx, garageID, quote.Issuer)
	if err != nil {
		return printmodel.Quote{}, err
	}

	return printmodel.Quote{
		Garage: garage, BillTo: billTo(quote.BillingParty), Number: quote.Number, Status: quote.Status, CustomerName: quote.CustomerName,
		VehiclePlate: quote.VehiclePlate, Notes: quote.Notes, Lines: quote.Lines, TotalAmount: quote.TotalAmount,
	}, nil
}

// RepairOrderPDF renders a repair order as a PDF (FR-DOC-01), or prints it.
func (uc *DocumentUseCase) RepairOrderPDF(ctx context.Context, garageID, repairOrderID string, out Output) ([]byte, error) {
	ro, err := uc.RepairOrders.Get(ctx, garageID, repairOrderID)
	if err != nil {
		return nil, toAppError("export repair order pdf", err)
	}

	garage, err := uc.letterhead(ctx, garageID, ro.Issuer)
	if err != nil {
		return nil, err
	}

	return uc.pdf(ctx, garageID, repairOrderID, printmodel.RepairOrder{
		Garage: garage, BillTo: billTo(ro.BillingParty), Number: ro.Number, Status: ro.Status, CustomerName: ro.CustomerName,
		VehiclePlate: ro.VehiclePlate, Lines: ro.Lines, TotalAmount: ro.TotalAmount,
	}, out)
}

// SettlementReceiptPDF renders a settlement as a receipt PDF (FR-DOC-01), or
// prints it.
func (uc *DocumentUseCase) SettlementReceiptPDF(ctx context.Context, garageID, settlementID string, out Output) ([]byte, error) {
	settlement, err := uc.Settlements.Get(ctx, garageID, settlementID)
	if err != nil {
		return nil, toAppError("export settlement receipt pdf", err)
	}

	garage, err := uc.letterhead(ctx, garageID, settlement.Issuer)
	if err != nil {
		return nil, err
	}

	return uc.pdf(ctx, garageID, settlementID, printmodel.Settlement{
		Garage: garage, BillTo: billTo(settlement.BillingParty), Number: settlement.Number, Status: settlement.Status,
		CustomerName: settlement.CustomerName, VehiclePlate: settlement.VehiclePlate, TotalAmount: settlement.TotalAmount,
		PaidAmount: settlement.PaidAmount, Payments: settlement.Payments,
	}, out)
}

// PaymentVoucherPDF renders one payment voucher as a PDF in the 01-TT layout
// (FR-BIL-05), from the legal identity it was issued with, or prints it. The
// voucher's document id is the payment's.
func (uc *DocumentUseCase) PaymentVoucherPDF(ctx context.Context, garageID, settlementID, paymentID string, out Output) ([]byte, error) {
	m, err := uc.voucherModel(ctx, garageID, settlementID, paymentID)
	if err != nil {
		return nil, err
	}

	return uc.pdf(ctx, garageID, paymentID, m, out)
}

// PaymentVoucherEscPos prints a payment voucher on a K80 or K57 roll
// (FR-DOC-06).
func (uc *DocumentUseCase) PaymentVoucherEscPos(
	ctx context.Context, garageID, settlementID, paymentID string, paper printmodel.Paper,
) ([]byte, error) {
	m, err := uc.voucherModel(ctx, garageID, settlementID, paymentID)
	if err != nil {
		return nil, err
	}

	return uc.roll(ctx, garageID, paymentID, m, paper)
}

func (uc *DocumentUseCase) voucherModel(ctx context.Context, garageID, settlementID, paymentID string) (printmodel.PaymentVoucher, error) {
	settlement, err := uc.Settlements.Get(ctx, garageID, settlementID)
	if err != nil {
		return printmodel.PaymentVoucher{}, toAppError("print payment voucher", err)
	}

	voucher, ok := findVoucher(settlement.Vouchers, paymentID)
	if !ok {
		return printmodel.PaymentVoucher{}, apperror.New(apperror.CodeNotFound, "payment not found")
	}

	garage, err := uc.letterhead(ctx, garageID, voucher.Issuer)
	if err != nil {
		return printmodel.PaymentVoucher{}, err
	}

	return printmodel.PaymentVoucher{
		Garage: garage, Number: voucher.Number, Date: voucher.Date, PayerName: voucher.PayerName,
		PayerAddress: voucher.PayerAddress, Reason: voucher.Reason, Amount: voucher.Amount, Method: voucher.Method,
		SettlementNumber: settlement.Number, CollectorName: voucher.CollectorName,
		Voided: voucher.Voided, VoidReason: voucher.VoidReason,
	}, nil
}

// PaymentOutVoucherPDF renders a payment-out voucher as a PDF in the 02-TT
// layout (FR-BIL-07), from the legal identity it was issued with, or prints
// it.
func (uc *DocumentUseCase) PaymentOutVoucherPDF(ctx context.Context, garageID, voucherID string, out Output) ([]byte, error) {
	if uc.Payables == nil {
		return nil, apperror.Internal("export payment-out voucher pdf", errPayablesNotWired)
	}

	voucher, err := uc.Payables.PaymentOutVoucher(ctx, garageID, voucherID)
	if err != nil {
		return nil, toAppError("export payment-out voucher pdf", err)
	}

	garage, err := uc.letterhead(ctx, garageID, voucher.Issuer)
	if err != nil {
		return nil, err
	}

	return uc.pdf(ctx, garageID, voucherID, printmodel.PaymentOutVoucher{
		Garage: garage, Number: voucher.Number, Date: voucher.Date, PayeeName: voucher.PayeeName, PayeeAddress: voucher.PayeeAddress,
		Reason: voucher.Reason, Amount: voucher.Amount, Method: voucher.Method, Receipts: voucher.Receipts,
		IssuerName: voucher.IssuerName, Voided: voucher.Voided, VoidReason: voucher.VoidReason,
	}, out)
}

// GoodsReceiptPDF renders a goods receipt as a PDF (FR-INV-06), or prints it.
func (uc *DocumentUseCase) GoodsReceiptPDF(ctx context.Context, garageID, receiptID string, out Output) ([]byte, error) {
	receipt, err := uc.Inventory.GoodsReceipt(ctx, garageID, receiptID)
	if err != nil {
		return nil, toAppError("export goods receipt pdf", err)
	}

	garage, err := uc.letterhead(ctx, garageID, issuer.Issuer{})
	if err != nil {
		return nil, err
	}

	return uc.pdf(ctx, garageID, receiptID, printmodel.GoodsReceipt{
		Garage: garage, Number: receipt.Number, Status: receipt.Status, Date: receipt.Date,
		DeliveryNoteNumber: receipt.DeliveryNoteNumber, Notes: receipt.Notes, Lines: receipt.Lines,
		ShowCost: receipt.ShowCost, TotalAmount: receipt.TotalAmount,
	}, out)
}

// PurchaseOrderPDF renders a purchase order as a PDF (FR-INV-16), or prints
// it. Prices are on it only for a caller who may see costs.
func (uc *DocumentUseCase) PurchaseOrderPDF(ctx context.Context, garageID, orderID string, out Output) ([]byte, error) {
	order, err := uc.Inventory.PurchaseOrder(ctx, garageID, orderID)
	if err != nil {
		return nil, toAppError("export purchase order pdf", err)
	}

	garage, err := uc.letterhead(ctx, garageID, issuer.Issuer{})
	if err != nil {
		return nil, err
	}

	return uc.pdf(ctx, garageID, orderID, printmodel.PurchaseOrder{
		Garage: garage, Number: order.Number, Status: order.Status, Date: order.Date, ExpectedDate: order.ExpectedDate,
		SupplierName: order.SupplierName, Notes: order.Notes, Lines: order.Lines, ShowCost: order.ShowCost, TotalAmount: order.TotalAmount,
	}, out)
}

// StockIssuePDF renders a repair order's stock issue (phiếu xuất kho) as a
// PDF (FR-INV-20), or prints it. The document id is the repair order's.
func (uc *DocumentUseCase) StockIssuePDF(ctx context.Context, garageID, repairOrderID string, out Output) ([]byte, error) {
	issue, err := uc.Inventory.StockIssue(ctx, garageID, repairOrderID)
	if err != nil {
		return nil, toAppError("export stock issue pdf", err)
	}

	garage, err := uc.letterhead(ctx, garageID, issuer.Issuer{})
	if err != nil {
		return nil, err
	}

	return uc.pdf(ctx, garageID, repairOrderID, printmodel.StockIssue{
		Garage: garage, Number: issue.Number, Status: issue.Status, RepairOrderNumber: issue.RepairOrderNumber,
		PostedAt: issue.PostedAt, PostedBy: issue.PostedBy, Lines: issue.Lines,
	}, out)
}
