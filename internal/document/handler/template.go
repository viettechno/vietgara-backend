package handler

import (
	"context"

	documentv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/document/v1"
	"google.golang.org/genproto/googleapis/api/httpbody"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/viettechno/vietgara-backend/internal/document/design"
	"github.com/viettechno/vietgara-backend/internal/document/printmodel"
	"github.com/viettechno/vietgara-backend/internal/document/usecase"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
)

// The RPCs of Release 13.2: the garage's own templates (FR-DOC-09).

// ListPrintTemplates returns the garage's templates.
func (s *Server) ListPrintTemplates(
	ctx context.Context, req *documentv1.ListPrintTemplatesRequest,
) (*documentv1.ListPrintTemplatesResponse, error) {
	list, err := s.uc.PrintTemplates(ctx, req.GetGarageId())
	if err != nil {
		return nil, apperror.ToGRPCError(err)
	}

	resp := &documentv1.ListPrintTemplatesResponse{Templates: make([]*documentv1.PrintTemplate, 0, len(list))}
	for _, t := range list {
		resp.Templates = append(resp.Templates, templateToProto(t))
	}

	return resp, nil
}

// CreatePrintTemplate starts a template.
func (s *Server) CreatePrintTemplate(ctx context.Context, req *documentv1.CreatePrintTemplateRequest) (*documentv1.PrintTemplate, error) {
	t, paper, err := templateKind(req.GetTemplate().GetDocumentType(), req.GetTemplate().GetPaperSize())
	if err != nil {
		return nil, apperror.ToGRPCError(err)
	}

	created, err := s.uc.CreatePrintTemplate(ctx, req.GetGarageId(), usecase.PrintTemplate{
		Type: t, Paper: paper, Name: req.GetTemplate().GetName(), Draft: layoutFromProto(req.GetTemplate().GetDraft()),
	})
	if err != nil {
		return nil, apperror.ToGRPCError(err)
	}

	return templateToProto(created), nil
}

// UpdatePrintTemplate replaces the name and the draft.
func (s *Server) UpdatePrintTemplate(ctx context.Context, req *documentv1.UpdatePrintTemplateRequest) (*documentv1.PrintTemplate, error) {
	updated, err := s.uc.UpdatePrintTemplate(ctx, req.GetGarageId(), req.GetTemplateId(), usecase.PrintTemplate{
		Name: req.GetTemplate().GetName(), Draft: layoutFromProto(req.GetTemplate().GetDraft()),
	})
	if err != nil {
		return nil, apperror.ToGRPCError(err)
	}

	return templateToProto(updated), nil
}

// PublishPrintTemplate publishes the draft.
func (s *Server) PublishPrintTemplate(ctx context.Context, req *documentv1.PublishPrintTemplateRequest) (*documentv1.PrintTemplate, error) {
	published, err := s.uc.PublishPrintTemplate(ctx, req.GetGarageId(), req.GetTemplateId())
	if err != nil {
		return nil, apperror.ToGRPCError(err)
	}

	return templateToProto(published), nil
}

// ResetPrintTemplate restores the built-in template for new prints.
func (s *Server) ResetPrintTemplate(ctx context.Context, req *documentv1.ResetPrintTemplateRequest) (*documentv1.PrintTemplate, error) {
	reset, err := s.uc.ResetPrintTemplate(ctx, req.GetGarageId(), req.GetTemplateId())
	if err != nil {
		return nil, apperror.ToGRPCError(err)
	}

	return templateToProto(reset), nil
}

// PreviewPrintTemplate renders a layout with sample data.
func (s *Server) PreviewPrintTemplate(ctx context.Context, req *documentv1.PreviewPrintTemplateRequest) (*httpbody.HttpBody, error) {
	t, paper, err := templateKind(req.GetDocumentType(), req.GetPaperSize())
	if err != nil {
		return nil, apperror.ToGRPCError(err)
	}

	data, contentType, err := s.uc.PreviewPrintTemplate(ctx, req.GetGarageId(), t, paper, layoutFromProto(req.GetLayout()))
	if err != nil {
		return nil, apperror.ToGRPCError(err)
	}

	return &httpbody.HttpBody{ContentType: contentType, Data: data}, nil
}

// GetDefaultPrintLayout returns a layout close to the built-in template.
func (s *Server) GetDefaultPrintLayout(_ context.Context, req *documentv1.GetDefaultPrintLayoutRequest) (*documentv1.PrintLayout, error) {
	t, paper, err := templateKind(req.GetDocumentType(), req.GetPaperSize())
	if err != nil {
		return nil, apperror.ToGRPCError(err)
	}

	layout, err := usecase.DefaultPrintLayout(t, paper)
	if err != nil {
		return nil, apperror.ToGRPCError(err)
	}

	return layoutToProto(layout), nil
}

func templateKind(dt documentv1.DocumentType, size documentv1.PaperSize) (printmodel.DocumentType, printmodel.Paper, error) {
	t, ok := documentTypeFromProto[dt]
	if !ok {
		return "", "", apperror.Validation("documentType", apperror.IssueInvalid, "document type is invalid")
	}

	paper, ok := paperFromProtoAny[size]
	if !ok {
		return "", "", apperror.Validation("paperSize", apperror.IssueInvalid, "paper size is invalid")
	}

	return t, paper, nil
}

var blockTypeFromProto = map[documentv1.PrintBlockType]design.BlockType{
	documentv1.PrintBlockType_PRINT_BLOCK_TYPE_HEADER:     design.Header,
	documentv1.PrintBlockType_PRINT_BLOCK_TYPE_TITLE:      design.Title,
	documentv1.PrintBlockType_PRINT_BLOCK_TYPE_INFO:       design.Info,
	documentv1.PrintBlockType_PRINT_BLOCK_TYPE_ITEMS:      design.Items,
	documentv1.PrintBlockType_PRINT_BLOCK_TYPE_TOTALS:     design.Totals,
	documentv1.PrintBlockType_PRINT_BLOCK_TYPE_AMOUNT:     design.Amount,
	documentv1.PrintBlockType_PRINT_BLOCK_TYPE_NOTES:      design.Notes,
	documentv1.PrintBlockType_PRINT_BLOCK_TYPE_TEXT:       design.Text,
	documentv1.PrintBlockType_PRINT_BLOCK_TYPE_SIGNATURES: design.Signatures,
	documentv1.PrintBlockType_PRINT_BLOCK_TYPE_DIVIDER:    design.Divider,
	documentv1.PrintBlockType_PRINT_BLOCK_TYPE_SPACER:     design.Spacer,
}

var blockTypeToProto = func() map[design.BlockType]documentv1.PrintBlockType {
	out := make(map[design.BlockType]documentv1.PrintBlockType, len(blockTypeFromProto))
	for proto, b := range blockTypeFromProto {
		out[b] = proto
	}

	return out
}()

// layoutFromProto converts a layout; an unknown block type becomes an empty
// one, which validation refuses.
func layoutFromProto(l *documentv1.PrintLayout) design.Layout {
	out := design.Layout{Style: design.Style{
		FontSize: int(l.GetStyle().GetFontSize()), MarginMM: int(l.GetStyle().GetMarginMm()), Accent: l.GetStyle().GetAccentColor(),
	}}

	for _, b := range l.GetBlocks() {
		out.Blocks = append(out.Blocks, design.Block{
			Type: blockTypeFromProto[b.GetType()], Text: b.GetText(), ShowLogo: b.GetShowLogo(),
			Fields: b.GetFields(), Columns: b.GetColumns(), Align: b.GetAlign(),
		})
	}

	return out
}

func layoutToProto(l design.Layout) *documentv1.PrintLayout {
	out := &documentv1.PrintLayout{Style: &documentv1.PrintLayoutStyle{
		FontSize: int32(l.Style.FontSize), MarginMm: int32(l.Style.MarginMM), AccentColor: l.Style.Accent, //nolint:gosec // validated, 8 to 25
	}}

	for _, b := range l.Blocks {
		out.Blocks = append(out.Blocks, &documentv1.PrintBlock{
			Type: blockTypeToProto[b.Type], Text: b.Text, ShowLogo: b.ShowLogo, Fields: b.Fields, Columns: b.Columns, Align: b.Align,
		})
	}

	return out
}

func templateToProto(t usecase.PrintTemplate) *documentv1.PrintTemplate {
	out := &documentv1.PrintTemplate{
		Id: t.ID, DocumentType: documentTypeToProto[t.Type], PaperSize: paperToProtoAny[t.Paper], Name: t.Name,
		Draft: layoutToProto(t.Draft), PublishedVersion: int32(t.PublishedVersion), //nolint:gosec // a count of publishes
		Active: t.Active, DraftChanged: t.DraftChanged,
		CreatedAt: timestamppb.New(t.CreatedAt), UpdatedAt: timestamppb.New(t.UpdatedAt),
	}

	if !t.PublishedAt.IsZero() {
		out.PublishedAt = timestamppb.New(t.PublishedAt)
	}

	return out
}
