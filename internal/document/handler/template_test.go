package handler_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	documentv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/document/v1"

	"github.com/viettechno/vietgara-backend/internal/document/design"
	"github.com/viettechno/vietgara-backend/internal/document/handler"
	"github.com/viettechno/vietgara-backend/internal/document/printmodel"
	"github.com/viettechno/vietgara-backend/internal/document/usecase"
	"github.com/viettechno/vietgara-backend/internal/platform/access"
)

// memTemplates is an in-memory usecase.TemplateStore of one template.
type memTemplates struct{ list []usecase.PrintTemplate }

func (m *memTemplates) ListTemplates(context.Context, string) ([]usecase.PrintTemplate, error) {
	return m.list, nil
}

func (m *memTemplates) CreateTemplate(_ context.Context, _ string, t usecase.PrintTemplate) (usecase.PrintTemplate, error) {
	t.ID = "t-1"
	m.list = append(m.list, t)

	return t, nil
}

func (m *memTemplates) Template(_ context.Context, _, id string) (usecase.PrintTemplate, error) {
	if len(m.list) == 0 || m.list[0].ID != id {
		return usecase.PrintTemplate{}, usecase.ErrTemplateNotFound
	}

	return m.list[0], nil
}

func (m *memTemplates) UpdateTemplate(_ context.Context, _, id, name string, draft design.Layout) (usecase.PrintTemplate, error) {
	if len(m.list) == 0 || m.list[0].ID != id {
		return usecase.PrintTemplate{}, usecase.ErrTemplateNotFound
	}

	m.list[0].Name, m.list[0].Draft, m.list[0].DraftChanged = name, draft, true

	return m.list[0], nil
}

func (m *memTemplates) PublishTemplate(context.Context, string, string) (usecase.PrintTemplate, error) {
	m.list[0].PublishedVersion++
	m.list[0].Active, m.list[0].DraftChanged = true, false
	m.list[0].PublishedAt = m.list[0].UpdatedAt.Add(1)

	return m.list[0], nil
}

func (m *memTemplates) ResetTemplate(context.Context, string, string) (usecase.PrintTemplate, error) {
	m.list[0].Active = false

	return m.list[0], nil
}

func (m *memTemplates) ActiveVersion(context.Context, string, printmodel.DocumentType, printmodel.Paper) (usecase.TemplateVersion, bool, error) {
	return usecase.TemplateVersion{}, false, nil
}

func (m *memTemplates) Version(context.Context, string, string) (usecase.TemplateVersion, error) {
	return usecase.TemplateVersion{}, usecase.ErrTemplateNotFound
}

func TestTemplatePolicies(t *testing.T) {
	t.Parallel()

	p := handler.Policies()
	for _, method := range []string{
		documentv1.DocumentService_CreatePrintTemplate_FullMethodName, documentv1.DocumentService_UpdatePrintTemplate_FullMethodName,
		documentv1.DocumentService_PublishPrintTemplate_FullMethodName, documentv1.DocumentService_ResetPrintTemplate_FullMethodName,
	} {
		assert.Equal(t, access.GarageWrite, p[method].Garage.Permission, method)
	}
}

func TestTemplateRPCs(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	uc := usecase.NewDocumentUseCase(e.quotes, e.repairOrders, e.settlements, e.stockMovements, e.revenue, e.garages, e.inventory, e.prints).
		WithTemplates(&memTemplates{})
	srv := handler.NewServer(uc)
	ctx := t.Context()

	layout, err := srv.GetDefaultPrintLayout(ctx, &documentv1.GetDefaultPrintLayoutRequest{
		GarageId: garageID, DocumentType: documentv1.DocumentType_DOCUMENT_TYPE_QUOTE, PaperSize: documentv1.PaperSize_PAPER_SIZE_K80,
	})
	require.NoError(t, err)
	require.NotEmpty(t, layout.GetBlocks())
	assert.Equal(t, documentv1.PrintBlockType_PRINT_BLOCK_TYPE_HEADER, layout.GetBlocks()[0].GetType())

	layout.Style = &documentv1.PrintLayoutStyle{FontSize: 9, AccentColor: "#102030"}

	created, err := srv.CreatePrintTemplate(ctx, &documentv1.CreatePrintTemplateRequest{GarageId: garageID, Template: &documentv1.PrintTemplate{
		DocumentType: documentv1.DocumentType_DOCUMENT_TYPE_QUOTE, PaperSize: documentv1.PaperSize_PAPER_SIZE_K80, Name: "Quầy", Draft: layout,
	}})
	require.NoError(t, err)
	assert.Equal(t, documentv1.PaperSize_PAPER_SIZE_K80, created.GetPaperSize())
	assert.Equal(t, documentv1.DocumentType_DOCUMENT_TYPE_QUOTE, created.GetDocumentType())
	assert.Equal(t, int32(9), created.GetDraft().GetStyle().GetFontSize())
	assert.Len(t, created.GetDraft().GetBlocks(), len(layout.GetBlocks()), "the layout goes and comes back whole")
	assert.Nil(t, created.GetPublishedAt())

	updated, err := srv.UpdatePrintTemplate(ctx, &documentv1.UpdatePrintTemplateRequest{GarageId: garageID, TemplateId: created.GetId(), Template: &documentv1.PrintTemplate{
		Name: "Quầy 2", Draft: &documentv1.PrintLayout{Blocks: []*documentv1.PrintBlock{{Type: documentv1.PrintBlockType_PRINT_BLOCK_TYPE_TEXT, Text: "Xin chào", Align: "center"}}},
	}})
	require.NoError(t, err)
	assert.True(t, updated.GetDraftChanged())
	assert.Equal(t, "Xin chào", updated.GetDraft().GetBlocks()[0].GetText())

	published, err := srv.PublishPrintTemplate(ctx, &documentv1.PublishPrintTemplateRequest{GarageId: garageID, TemplateId: created.GetId()})
	require.NoError(t, err)
	assert.Equal(t, int32(1), published.GetPublishedVersion())
	assert.NotNil(t, published.GetPublishedAt())

	reset, err := srv.ResetPrintTemplate(ctx, &documentv1.ResetPrintTemplateRequest{GarageId: garageID, TemplateId: created.GetId()})
	require.NoError(t, err)
	assert.False(t, reset.GetActive())

	list, err := srv.ListPrintTemplates(ctx, &documentv1.ListPrintTemplatesRequest{GarageId: garageID})
	require.NoError(t, err)
	assert.Len(t, list.GetTemplates(), 1)

	e.garages.EXPECT().Get(anyArg, garageID).Return(defaultGarage(), nil)

	body, err := srv.PreviewPrintTemplate(ctx, &documentv1.PreviewPrintTemplateRequest{
		GarageId: garageID, DocumentType: documentv1.DocumentType_DOCUMENT_TYPE_QUOTE, PaperSize: documentv1.PaperSize_PAPER_SIZE_K80, Layout: layout,
	})
	require.NoError(t, err)
	assert.Equal(t, "image/png", body.GetContentType())

	for name, call := range map[string]func() error{
		"an unknown block": func() error {
			_, err := srv.PreviewPrintTemplate(ctx, &documentv1.PreviewPrintTemplateRequest{
				GarageId: garageID, DocumentType: documentv1.DocumentType_DOCUMENT_TYPE_QUOTE, PaperSize: documentv1.PaperSize_PAPER_SIZE_A4,
				Layout: &documentv1.PrintLayout{Blocks: []*documentv1.PrintBlock{{Type: 99}}},
			})

			return err
		},
		"no document type": func() error {
			_, err := srv.GetDefaultPrintLayout(ctx, &documentv1.GetDefaultPrintLayoutRequest{GarageId: garageID, PaperSize: documentv1.PaperSize_PAPER_SIZE_A4})

			return err
		},
		"no paper": func() error {
			_, err := srv.CreatePrintTemplate(ctx, &documentv1.CreatePrintTemplateRequest{GarageId: garageID, Template: &documentv1.PrintTemplate{
				DocumentType: documentv1.DocumentType_DOCUMENT_TYPE_QUOTE,
			}})

			return err
		},
		"a repair order": func() error {
			_, err := srv.GetDefaultPrintLayout(ctx, &documentv1.GetDefaultPrintLayoutRequest{
				GarageId: garageID, DocumentType: documentv1.DocumentType_DOCUMENT_TYPE_REPAIR_ORDER, PaperSize: documentv1.PaperSize_PAPER_SIZE_A4,
			})

			return err
		},
		"a bad preview type": func() error {
			_, err := srv.PreviewPrintTemplate(ctx, &documentv1.PreviewPrintTemplateRequest{GarageId: garageID})

			return err
		},
	} {
		assert.Equal(t, codes.InvalidArgument, status.Code(call()), name)
	}

	_, err = srv.UpdatePrintTemplate(ctx, &documentv1.UpdatePrintTemplateRequest{GarageId: garageID, TemplateId: "missing", Template: &documentv1.PrintTemplate{Name: "x"}})
	assert.Equal(t, codes.NotFound, status.Code(err))
}

func TestTemplateRPCsNotWired(t *testing.T) {
	t.Parallel()

	srv, _ := newPrintingServer(t)
	ctx := t.Context()

	_, err := srv.ListPrintTemplates(ctx, &documentv1.ListPrintTemplatesRequest{GarageId: garageID})
	assert.Equal(t, codes.Internal, status.Code(err))
	_, err = srv.CreatePrintTemplate(ctx, &documentv1.CreatePrintTemplateRequest{GarageId: garageID, Template: &documentv1.PrintTemplate{
		DocumentType: documentv1.DocumentType_DOCUMENT_TYPE_QUOTE, PaperSize: documentv1.PaperSize_PAPER_SIZE_A4,
	}})
	assert.Equal(t, codes.Internal, status.Code(err))
	_, err = srv.PublishPrintTemplate(ctx, &documentv1.PublishPrintTemplateRequest{GarageId: garageID})
	assert.Equal(t, codes.Internal, status.Code(err))
	_, err = srv.ResetPrintTemplate(ctx, &documentv1.ResetPrintTemplateRequest{GarageId: garageID})
	assert.Equal(t, codes.Internal, status.Code(err))
}
