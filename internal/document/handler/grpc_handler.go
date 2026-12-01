// Package handler exposes the Document/Print module (FRD 3.13) as a gRPC
// service, served as REST through grpc-gateway. Each RPC returns
// google.api.HttpBody (raw PDF/Excel bytes with their content type)
// rather than JSON -- the one place in the API that isn't, since a
// document download doesn't fit a JSON envelope -- but it still runs
// through the same auth/garage middleware chain as every other RPC,
// unlike a plain HTTP handler registered outside it. No policy of its
// own: each export needs the permission of the data it renders
// (quote.read, billing.read, inventory.read), applied the same way
// every other read in that module is.
package handler

import (
	documentv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/document/v1"
	"google.golang.org/genproto/googleapis/api/httpbody"

	"github.com/viettechno/vietgara-backend/internal/document/usecase"
	"github.com/viettechno/vietgara-backend/internal/middleware"
	"github.com/viettechno/vietgara-backend/internal/platform/access"
	"github.com/viettechno/vietgara-backend/internal/platform/feature"
)

// Server implements documentv1.DocumentServiceServer.
type Server struct {
	documentv1.UnimplementedDocumentServiceServer

	uc *usecase.DocumentUseCase
}

// NewServer wires the handler to its use case.
func NewServer(uc *usecase.DocumentUseCase) *Server {
	return &Server{uc: uc}
}

// Policies declares the permission every RPC requires in its garage,
// matching the module whose data it renders, and the plan feature of that
// module: documents of the core modules are core, the inventory, receivable
// and report documents belong to their features.
func Policies() middleware.Policies {
	quoteRead := access.Requires(access.QuoteRead)
	repairOrderRead := access.Requires(access.RepairOrderRead)
	billingRead := access.Requires(access.BillingRead)
	inventoryRead := access.Requires(access.InventoryRead)
	reportRead := access.Requires(access.ReportRead)
	costRead := access.Requires(access.InventoryCostRead)

	return middleware.InFeature(feature.Core, middleware.Policies{
		documentv1.DocumentService_ExportQuotePdf_FullMethodName:             middleware.GarageMethod(quoteRead),
		documentv1.DocumentService_ExportRepairOrderPdf_FullMethodName:       middleware.GarageMethod(repairOrderRead),
		documentv1.DocumentService_ExportSettlementReceiptPdf_FullMethodName: middleware.GarageMethod(billingRead),
		documentv1.DocumentService_ExportPaymentVoucherPdf_FullMethodName:    middleware.GarageMethod(billingRead),
		documentv1.DocumentService_ExportStockMovementsExcel_FullMethodName:  middleware.GarageMethod(inventoryRead).In(feature.Inventory),
		documentv1.DocumentService_ExportRevenueExcel_FullMethodName:         middleware.GarageMethod(reportRead).In(feature.Reports),
		documentv1.DocumentService_ExportGoodsReceiptPdf_FullMethodName:      middleware.GarageMethod(inventoryRead).In(feature.Inventory),
		documentv1.DocumentService_ExportPurchaseOrderPdf_FullMethodName:     middleware.GarageMethod(inventoryRead).In(feature.Inventory),
		documentv1.DocumentService_PrintPurchaseOrderPdf_FullMethodName:      middleware.GarageMethod(inventoryRead).In(feature.Inventory),
		documentv1.DocumentService_ExportStockIssuePdf_FullMethodName:        middleware.GarageMethod(inventoryRead).In(feature.Inventory),
		documentv1.DocumentService_ExportStockCountExcel_FullMethodName:      middleware.GarageMethod(inventoryRead).In(feature.Inventory),
		documentv1.DocumentService_ExportPurchasesExcel_FullMethodName:       middleware.GarageMethod(costRead).In(feature.Inventory),
		documentv1.DocumentService_ExportStockValuationExcel_FullMethodName:  middleware.GarageMethod(costRead).In(feature.Inventory),

		documentv1.DocumentService_ExportSupplierPayablesExcel_FullMethodName:         middleware.GarageMethod(billingRead).In(feature.Receivables),
		documentv1.DocumentService_ExportPaymentOutVoucherPdf_FullMethodName:          middleware.GarageMethod(billingRead).In(feature.Receivables),
		documentv1.DocumentService_PrintPaymentOutVoucherPdf_FullMethodName:           middleware.GarageMethod(billingRead).In(feature.Receivables),
		documentv1.DocumentService_ExportReceivablesExcel_FullMethodName:              middleware.GarageMethod(billingRead).In(feature.Receivables),
		documentv1.DocumentService_ExportReceivableReconciliationExcel_FullMethodName: middleware.GarageMethod(billingRead).In(feature.Receivables),

		documentv1.DocumentService_PrintQuotePdf_FullMethodName:             middleware.GarageMethod(quoteRead),
		documentv1.DocumentService_PrintRepairOrderPdf_FullMethodName:       middleware.GarageMethod(repairOrderRead),
		documentv1.DocumentService_PrintSettlementReceiptPdf_FullMethodName: middleware.GarageMethod(billingRead),
		documentv1.DocumentService_PrintPaymentVoucherPdf_FullMethodName:    middleware.GarageMethod(billingRead),
		documentv1.DocumentService_PrintGoodsReceiptPdf_FullMethodName:      middleware.GarageMethod(inventoryRead).In(feature.Inventory),
		documentv1.DocumentService_PrintStockIssuePdf_FullMethodName:        middleware.GarageMethod(inventoryRead).In(feature.Inventory),

		// The print settings belong to the garage, like its profile.
		documentv1.DocumentService_GetPrintSettings_FullMethodName:   middleware.GarageMethod(access.Member()),
		documentv1.DocumentService_UpdatePrintSetting_FullMethodName: middleware.GarageMethod(access.Requires(access.GarageWrite)),

		// Release 13.0: the printers belong to the garage too; any member
		// tests one from the device it prints from. A roll print needs the
		// permission of its document, a label the one that reads parts.
		documentv1.DocumentService_ListPrinters_FullMethodName:              middleware.GarageMethod(access.Member()),
		documentv1.DocumentService_CreatePrinter_FullMethodName:             middleware.GarageMethod(access.Requires(access.GarageWrite)),
		documentv1.DocumentService_UpdatePrinter_FullMethodName:             middleware.GarageMethod(access.Requires(access.GarageWrite)),
		documentv1.DocumentService_DeletePrinter_FullMethodName:             middleware.GarageMethod(access.Requires(access.GarageWrite)),
		documentv1.DocumentService_PrintPrinterTestPage_FullMethodName:      middleware.GarageMethod(access.Member()),
		documentv1.DocumentService_PrintQuoteEscPos_FullMethodName:          middleware.GarageMethod(quoteRead),
		documentv1.DocumentService_PrintPaymentVoucherEscPos_FullMethodName: middleware.GarageMethod(billingRead),
		documentv1.DocumentService_PrintPartLabels_FullMethodName:           middleware.GarageMethod(access.Requires(access.CatalogueRead)),

		// Release 13.1: the print agents belong to the garage like its
		// printers. A print job needs the permission of the document it
		// prints, which the use case checks (the document is in the body);
		// pairing is the agent's own public call, its code the credential.
		documentv1.DocumentService_ListPrintAgents_FullMethodName:            middleware.GarageMethod(access.Member()),
		documentv1.DocumentService_CreatePrintAgent_FullMethodName:           middleware.GarageMethod(access.Requires(access.GarageWrite)),
		documentv1.DocumentService_IssuePrintAgentPairingCode_FullMethodName: middleware.GarageMethod(access.Requires(access.GarageWrite)),
		documentv1.DocumentService_DeletePrintAgent_FullMethodName:           middleware.GarageMethod(access.Requires(access.GarageWrite)),
		documentv1.DocumentService_CreatePrintJob_FullMethodName:             middleware.IdempotentGarageMethod(access.Member()),
		documentv1.DocumentService_GetPrintJob_FullMethodName:                middleware.GarageMethod(access.Member()),
		documentv1.PrintAgentService_PairPrintAgent_FullMethodName:           middleware.PublicMethod(),

		// Release 13.2: the garage's templates belong to it like its profile;
		// any member reads them and previews a layout.
		documentv1.DocumentService_ListPrintTemplates_FullMethodName:    middleware.GarageMethod(access.Member()),
		documentv1.DocumentService_CreatePrintTemplate_FullMethodName:   middleware.GarageMethod(access.Requires(access.GarageWrite)),
		documentv1.DocumentService_UpdatePrintTemplate_FullMethodName:   middleware.GarageMethod(access.Requires(access.GarageWrite)),
		documentv1.DocumentService_PublishPrintTemplate_FullMethodName:  middleware.GarageMethod(access.Requires(access.GarageWrite)),
		documentv1.DocumentService_ResetPrintTemplate_FullMethodName:    middleware.GarageMethod(access.Requires(access.GarageWrite)),
		documentv1.DocumentService_PreviewPrintTemplate_FullMethodName:  middleware.GarageMethod(access.Member()),
		documentv1.DocumentService_GetDefaultPrintLayout_FullMethodName: middleware.GarageMethod(access.Member()),
	})
}

func pdfBody(data []byte) *httpbody.HttpBody {
	return &httpbody.HttpBody{ContentType: "application/pdf", Data: data}
}

func excelBody(data []byte) *httpbody.HttpBody {
	return &httpbody.HttpBody{
		ContentType: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", Data: data,
	}
}
