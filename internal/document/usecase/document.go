// Package usecase renders the documents of the Document/Print module
// (FRD 3.13): the PDFs of quotes, repair orders, settlements, payment
// vouchers, goods receipts and stock issues (FR-DOC-01, FR-DOC-04) and the
// inventory, revenue and stock movement reports as Excel workbooks
// (FR-DOC-02). Every document is generated fresh from the owning module's
// own data, read through narrow reader interfaces implemented by adapters in
// cmd/server, the same cross-module decoupling pattern used everywhere else
// (HLD Section 2). The module owns the print settings of a garage and the
// log of its prints (Release 10.0), see print.go.
package usecase

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/viettechno/vietgara-backend/internal/document/printmodel"
	"github.com/viettechno/vietgara-backend/internal/document/render"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
	"github.com/viettechno/vietgara-backend/pkg/billingparty"
	"github.com/viettechno/vietgara-backend/pkg/issuer"
)

// QuoteInfo is the Quote & Pricing module's view of a quote that
// Document/Print needs to render its PDF.
type QuoteInfo struct {
	Number, Status, CustomerName, VehiclePlate, Notes string
	Lines                                             []printmodel.DocumentLine
	TotalAmount                                       int64
	// Issuer is the garage's legal identity when the quote was issued
	// (FR-TEN-06).
	Issuer issuer.Issuer
	// BillingParty is who the quote is billed to (FR-CUS-07).
	BillingParty billingparty.Party
}

// QuoteReader reads a quote for PDF export; implemented by an adapter
// over the Quote & Pricing module in cmd/server. Returns an
// *apperror.AppError directly (e.g. apperror.NotFound) rather than a
// module-specific sentinel -- this module has no domain errors of its
// own to translate into, unlike a module with its own business rules.
type QuoteReader interface {
	Get(ctx context.Context, garageID, quoteID string) (QuoteInfo, error)
}

// RepairOrderInfo is the Repair Order module's view of a repair order
// that Document/Print needs to render its PDF.
type RepairOrderInfo struct {
	Number, Status, CustomerName, VehiclePlate string
	Lines                                      []printmodel.DocumentLine
	TotalAmount                                int64
	// Issuer is the garage's legal identity when the repair order was
	// created (FR-TEN-06).
	Issuer issuer.Issuer
	// BillingParty is who the repair order is billed to (FR-CUS-07).
	BillingParty billingparty.Party
}

// RepairOrderReader reads a repair order for PDF export; implemented by
// an adapter over the Repair Order module in cmd/server.
type RepairOrderReader interface {
	Get(ctx context.Context, garageID, repairOrderID string) (RepairOrderInfo, error)
}

// SettlementInfo is the Billing & Settlement module's view of a
// settlement that Document/Print needs to render its receipt PDF.
type SettlementInfo struct {
	Number, Status, CustomerName, VehiclePlate string
	TotalAmount, PaidAmount                    int64
	// Payments are the payments that count, for the receipt.
	Payments []printmodel.PaymentRow
	// Vouchers are every payment voucher of the settlement, voided ones
	// included.
	Vouchers []VoucherInfo
	// Issuer is the garage's legal identity when the settlement was
	// created (FR-TEN-06).
	Issuer issuer.Issuer
	// BillingParty is who the settlement is billed to (FR-CUS-07).
	BillingParty billingparty.Party
}

// VoucherInfo is one payment voucher (phiếu thu) of a settlement.
type VoucherInfo struct {
	ID, Number, Date, PayerName, PayerAddress, Reason, Method, CollectorName string
	Amount                                                                   int64
	Voided                                                                   bool
	VoidReason                                                               string
	// Issuer is the garage's legal identity when the voucher was issued
	// (FR-TEN-06).
	Issuer issuer.Issuer
}

// SettlementReader reads a settlement for receipt PDF export; implemented
// by an adapter over the Billing & Settlement module in cmd/server.
type SettlementReader interface {
	Get(ctx context.Context, garageID, settlementID string) (SettlementInfo, error)
}

// GoodsReceiptInfo is the Inventory module's view of a goods receipt that
// Document/Print needs to render its PDF.
type GoodsReceiptInfo struct {
	Number, Status, Date, DeliveryNoteNumber, Notes string
	Lines                                           []printmodel.GoodsReceiptRow
	// ShowCost is false for a caller without inventory.cost.read: the
	// document then prints quantities only (FR-INV-08).
	ShowCost    bool
	TotalAmount int64
}

// PurchaseOrderInfo is the Inventory module's view of a purchase order that
// Document/Print needs to render its PDF.
type PurchaseOrderInfo struct {
	Number, Status, Date, ExpectedDate, SupplierName, Notes string
	Lines                                                   []printmodel.PurchaseOrderRow
	// ShowCost is false for a caller without inventory.cost.read: the
	// document then prints quantities only.
	ShowCost    bool
	TotalAmount int64
}

// StockIssueInfo is the Inventory module's view of a stock issue that
// Document/Print needs to render its PDF.
type StockIssueInfo struct {
	Number, Status, RepairOrderNumber, PostedAt, PostedBy string
	Lines                                                 []printmodel.StockIssueRow
}

// StockCountInfo is the Inventory module's view of a stock count that
// Document/Print needs to render its workbook.
type StockCountInfo struct {
	Number string
	Rows   []render.StockCountRow
	// ShowCost is false for a caller without inventory.cost.read: the sheet
	// then has no cost columns (FR-INV-08).
	ShowCost   bool
	TotalValue int64
}

// InventoryDocumentReader reads the Release 7.0 inventory documents and
// reports; implemented by an adapter over the Inventory module in
// cmd/server. The two reports need inventory.cost.read, which the RPC
// policy checks.
type InventoryDocumentReader interface {
	GoodsReceipt(ctx context.Context, garageID, receiptID string) (GoodsReceiptInfo, error)
	// PurchaseOrder returns a purchase order for its PDF (FR-INV-16).
	PurchaseOrder(ctx context.Context, garageID, orderID string) (PurchaseOrderInfo, error)
	// StockIssue returns the stock issue of a repair order.
	StockIssue(ctx context.Context, garageID, repairOrderID string) (StockIssueInfo, error)
	// Purchases lists the purchases report; from is inclusive and to
	// exclusive, "YYYY-MM-DD" or empty.
	Purchases(ctx context.Context, garageID, supplierID, from, to string) ([]render.PurchaseRow, int64, error)
	// StockCount returns a stock count for its Excel export (FR-INV-12).
	StockCount(ctx context.Context, garageID, countID string) (StockCountInfo, error)
	// Valuation lists the stock valuation at a date ("YYYY-MM-DD", empty for
	// today).
	Valuation(ctx context.Context, garageID, at string) ([]render.ValuationRow, int64, error)
}

// StockMovementReader reads the stock movement report for Excel export;
// implemented by an adapter over the Inventory module in cmd/server.
type StockMovementReader interface {
	List(ctx context.Context, garageID, itemID string) ([]render.StockMovementRow, error)
}

// RevenueInfo is a garage's revenue bucketed by period, as the Reporting
// module reports it.
type RevenueInfo struct {
	Points      []render.RevenueRow
	TotalAmount int64
}

// RevenueReader reads the revenue report for Excel export; implemented by an
// adapter over the Reporting module in cmd/server. period is "day", "month",
// "quarter" or "year"; from is inclusive, to exclusive.
type RevenueReader interface {
	Revenue(ctx context.Context, garageID, period string, from, to time.Time) (RevenueInfo, error)
}

// ReceivableReader reads the receivables for Excel export (Release 11.0);
// implemented by an adapter over the Receivables module in cmd/server. The
// filters are those of ReceivableService.ListReceivables.
type ReceivableReader interface {
	Receivables(ctx context.Context, garageID, customerID, query string, overdueOnly, includePaid bool) ([]render.ReceivableRow, error)
	// Reconciliation reconciles the period [from, to) of "YYYY-MM-DD" days.
	Reconciliation(ctx context.Context, garageID, from, to string) (render.ReconciliationData, error)
}

// PaymentOutInfo is a payment-out voucher as the Document module prints it.
type PaymentOutInfo struct {
	Number       string
	Date         string
	PayeeName    string
	PayeeAddress string
	Reason       string
	Amount       int64
	Method       string
	Receipts     []printmodel.PaymentOutReceiptRow
	IssuerName   string
	// Issuer is the legal identity the voucher was issued with.
	Issuer     issuer.Issuer
	Voided     bool
	VoidReason string
}

// PayableReader reads the supplier payables and payment-out vouchers for the
// documents of Release 11.0; implemented by an adapter over the Receivables
// module in cmd/server. The filters are those of
// PayableService.ListSupplierPayables.
type PayableReader interface {
	SupplierPayables(ctx context.Context, garageID, supplierID string, includePaid bool) ([]render.PayableRow, error)
	PaymentOutVoucher(ctx context.Context, garageID, voucherID string) (PaymentOutInfo, error)
}

// GarageHeaderInfo is the Tenant module's view of a garage that every
// document's letterhead needs.
type GarageHeaderInfo struct {
	// Name and Address are the legal name and address, or the trading ones
	// when the garage has no legal profile (FR-TEN-06).
	Name, Address, Phone string
	TaxCode              string
	Representative       string
	Bank                 string
	// Logo is the logo's image content, empty when the garage has none.
	Logo []byte
}

// GarageReader reads a garage's letterhead; implemented by an adapter
// over the Tenant module in cmd/server.
type GarageReader interface {
	// Get returns the garage's current letterhead, for a document that has
	// no snapshot of its own.
	Get(ctx context.Context, garageID string) (GarageHeaderInfo, error)
	// Logo returns the content of a logo by its object key.
	Logo(ctx context.Context, key string) ([]byte, error)
}

// DocumentUseCase implements every export of the Document/Print module.
type DocumentUseCase struct {
	Quotes         QuoteReader
	RepairOrders   RepairOrderReader
	Settlements    SettlementReader
	StockMovements StockMovementReader
	Revenue        RevenueReader
	Garages        GarageReader
	Inventory      InventoryDocumentReader
	Prints         PrintStore
	// Receivables serves the Excel exports of Release 11.0; set it with
	// WithReceivables.
	Receivables ReceivableReader
	// Payables serves the payables workbook and the payment-out voucher;
	// set it with WithPayables.
	Payables PayableReader
	// PrinterStore keeps the garage's printers and Parts reads the parts of
	// the labels (Release 13.0); set them with WithPrinting.
	PrinterStore PrinterStore
	Parts        PartReader
	// AgentStore and JobStore keep the print agents and their jobs, Tx
	// opens the transactions of the agents' own calls and AgentNotifier
	// wakes their connections (Release 13.1); set them with WithAgents.
	AgentStore    AgentStore
	JobStore      JobStore
	Tx            Transactor
	AgentNotifier AgentNotifier
	// Templates keeps the garage's own templates (Release 13.2); set it with
	// WithTemplates. Without it every document prints built-in templates.
	Templates TemplateStore
	// Now is the clock; time.Now when nil.
	Now func() time.Time
}

// WithAgents sets the stores, the transactions and the notifier of the
// print agents and returns uc.
func (uc *DocumentUseCase) WithAgents(agents AgentStore, jobs JobStore, tx Transactor, notifier AgentNotifier) *DocumentUseCase {
	uc.AgentStore, uc.JobStore, uc.Tx, uc.AgentNotifier = agents, jobs, tx, notifier

	return uc
}

func (uc *DocumentUseCase) now() time.Time {
	if uc.Now != nil {
		return uc.Now()
	}

	return time.Now()
}

// WithPrinting sets the printer store and the reader of the parts' labels and
// returns uc.
func (uc *DocumentUseCase) WithPrinting(printers PrinterStore, parts PartReader) *DocumentUseCase {
	uc.PrinterStore, uc.Parts = printers, parts

	return uc
}

// NewDocumentUseCase wires the use case to its dependencies.
func NewDocumentUseCase(
	quotes QuoteReader, repairOrders RepairOrderReader, settlements SettlementReader, stockMovements StockMovementReader,
	revenue RevenueReader, garages GarageReader, inventory InventoryDocumentReader, prints PrintStore,
) *DocumentUseCase {
	return &DocumentUseCase{
		Quotes: quotes, RepairOrders: repairOrders, Settlements: settlements, StockMovements: stockMovements,
		Revenue: revenue, Garages: garages, Inventory: inventory, Prints: prints,
	}
}

var (
	errReceivablesNotWired = errors.New("the receivables reader is not set")
	errPayablesNotWired    = errors.New("the payables reader is not set")
)

// WithPayables sets the reader of the payables documents and returns uc.
func (uc *DocumentUseCase) WithPayables(r PayableReader) *DocumentUseCase {
	uc.Payables = r

	return uc
}

// SupplierPayablesExcel renders the supplier payables as an Excel workbook
// (FR-DOC-02), with the filters of PayableService.ListSupplierPayables.
func (uc *DocumentUseCase) SupplierPayablesExcel(ctx context.Context, garageID, supplierID string, includePaid bool) ([]byte, error) {
	if uc.Payables == nil {
		return nil, apperror.Internal("export supplier payables excel", errPayablesNotWired)
	}

	rows, err := uc.Payables.SupplierPayables(ctx, garageID, supplierID, includePaid)
	if err != nil {
		return nil, toAppError("export supplier payables excel", err)
	}

	workbook, err := render.SupplierPayablesExcel(rows)
	if err != nil {
		return nil, apperror.Internal("export supplier payables excel", err)
	}

	return workbook, nil
}

// WithReceivables sets the reader of the receivables exports and returns uc.
func (uc *DocumentUseCase) WithReceivables(r ReceivableReader) *DocumentUseCase {
	uc.Receivables = r

	return uc
}

// ReceivablesExcel renders the receivables list as an Excel workbook
// (FR-DOC-02), with the filters of ReceivableService.ListReceivables.
func (uc *DocumentUseCase) ReceivablesExcel(ctx context.Context, garageID, customerID, query string, overdueOnly, includePaid bool) ([]byte, error) {
	if uc.Receivables == nil {
		return nil, apperror.Internal("export receivables excel", errReceivablesNotWired)
	}

	rows, err := uc.Receivables.Receivables(ctx, garageID, customerID, query, overdueOnly, includePaid)
	if err != nil {
		return nil, toAppError("export receivables excel", err)
	}

	workbook, err := render.ReceivablesExcel(rows)
	if err != nil {
		return nil, apperror.Internal("export receivables excel", err)
	}

	return workbook, nil
}

// ReconciliationExcel renders the reconciliation of the period [from, to) as an
// Excel workbook (FR-REC-04).
func (uc *DocumentUseCase) ReconciliationExcel(ctx context.Context, garageID, from, to string) ([]byte, error) {
	if uc.Receivables == nil {
		return nil, apperror.Internal("export reconciliation excel", errReceivablesNotWired)
	}

	data, err := uc.Receivables.Reconciliation(ctx, garageID, from, to)
	if err != nil {
		return nil, toAppError("export reconciliation excel", err)
	}

	workbook, err := render.ReconciliationExcel(data)
	if err != nil {
		return nil, apperror.Internal("export reconciliation excel", err)
	}

	return workbook, nil
}

func findVoucher(vouchers []VoucherInfo, paymentID string) (VoucherInfo, bool) {
	for _, v := range vouchers {
		if v.ID == paymentID {
			return v, true
		}
	}

	return VoucherInfo{}, false
}

// StockMovementsExcel renders the stock movement report as an Excel
// workbook (FR-DOC-02), the same data and filter as
// InventoryService.ListStockTransactions.
func (uc *DocumentUseCase) StockMovementsExcel(ctx context.Context, garageID, itemID string) ([]byte, error) {
	rows, err := uc.StockMovements.List(ctx, garageID, itemID)
	if err != nil {
		return nil, toAppError("export stock movements excel", err)
	}

	workbook, err := render.StockMovementsExcel(rows)
	if err != nil {
		return nil, apperror.Internal("export stock movements excel", err)
	}

	return workbook, nil
}

// RevenueExcel renders the revenue-by-period report as an Excel workbook
// (FR-DOC-02), the same data and range as ReportingService.GetRevenueReport.
func (uc *DocumentUseCase) RevenueExcel(ctx context.Context, garageID, period string, from, to time.Time) ([]byte, error) {
	info, err := uc.Revenue.Revenue(ctx, garageID, period, from, to)
	if err != nil {
		return nil, toAppError("export revenue excel", err)
	}

	workbook, err := render.RevenueExcel(info.Points, info.TotalAmount)
	if err != nil {
		return nil, apperror.Internal("export revenue excel", err)
	}

	return workbook, nil
}

// StockCountExcel renders a stock count as an Excel workbook for review
// (FR-INV-12).
func (uc *DocumentUseCase) StockCountExcel(ctx context.Context, garageID, countID string) ([]byte, error) {
	count, err := uc.Inventory.StockCount(ctx, garageID, countID)
	if err != nil {
		return nil, toAppError("export stock count excel", err)
	}

	workbook, err := render.StockCountExcel(count.Rows, count.ShowCost, count.TotalValue)
	if err != nil {
		return nil, apperror.Internal("export stock count excel", err)
	}

	return workbook, nil
}

// PurchasesExcel renders the purchases-by-supplier report as an Excel
// workbook (FR-INV-19), the same data and filters as
// InventoryService.GetPurchasesReport.
func (uc *DocumentUseCase) PurchasesExcel(ctx context.Context, garageID, supplierID, from, to string) ([]byte, error) {
	rows, total, err := uc.Inventory.Purchases(ctx, garageID, supplierID, from, to)
	if err != nil {
		return nil, toAppError("export purchases excel", err)
	}

	workbook, err := render.PurchasesExcel(rows, total)
	if err != nil {
		return nil, apperror.Internal("export purchases excel", err)
	}

	return workbook, nil
}

// StockValuationExcel renders the stock valuation report as an Excel
// workbook (FR-INV-07), the same data as
// InventoryService.GetStockValuationReport.
func (uc *DocumentUseCase) StockValuationExcel(ctx context.Context, garageID, at string) ([]byte, error) {
	rows, total, err := uc.Inventory.Valuation(ctx, garageID, at)
	if err != nil {
		return nil, toAppError("export stock valuation excel", err)
	}

	workbook, err := render.StockValuationExcel(rows, total)
	if err != nil {
		return nil, apperror.Internal("export stock valuation excel", err)
	}

	return workbook, nil
}

// letterhead returns the header a document prints: the garage's legal
// identity as it was when the document was issued (FR-TEN-06) or, for a
// document without a snapshot, the garage's current profile. A logo that
// cannot be read is left out.
func (uc *DocumentUseCase) letterhead(ctx context.Context, garageID string, snapshot issuer.Issuer) (printmodel.GarageHeader, error) {
	if snapshot.IsZero() {
		g, err := uc.Garages.Get(ctx, garageID)
		if err != nil {
			return printmodel.GarageHeader{}, apperror.Internal("read garage", err)
		}

		return printmodel.GarageHeader{
			Name: g.Name, Address: g.Address, Phone: g.Phone, TaxCode: g.TaxCode, Representative: g.Representative,
			Bank: g.Bank, Logo: g.Logo,
		}, nil
	}

	header := printmodel.GarageHeader{
		Name: snapshot.Name, Address: snapshot.Address, Phone: snapshot.Phone, TaxCode: snapshot.TaxCode,
		Representative: snapshot.Representative, Bank: snapshot.BankLine(),
	}

	if snapshot.LogoKey != "" {
		logo, err := uc.Garages.Logo(ctx, snapshot.LogoKey)
		if err != nil {
			slog.Warn("document: reading the logo failed", "garage_id", garageID, "key", snapshot.LogoKey, "error", err)
		} else {
			header.Logo = logo
		}
	}

	return header, nil
}

// billTo is the party a document prints under its header.
func billTo(p billingparty.Party) printmodel.BillTo {
	return printmodel.BillTo{Name: p.LegalName, TaxID: p.TaxID, Address: p.Address}
}

// toAppError passes an already-classified error (from a reader adapter)
// through unchanged, or wraps an unexpected one as internal -- this
// module has no domain errors of its own to classify against, unlike a
// module with its own business rules.
func toAppError(op string, err error) error {
	if _, ok := apperror.As(err); ok {
		return err
	}

	return apperror.Internal(op, err)
}
