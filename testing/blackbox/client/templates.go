package client

import (
	"context"
	"net/http"
	"net/url"

	documentv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/document/v1"
)

// The garage's own print templates (Release 13.2, API Specification Section
// 10.5).

func templatePath(garageID, templateID string) string {
	return garagePath(garageID) + "/print-templates/" + url.PathEscape(templateID)
}

// ListPrintTemplates returns the garage's templates.
func (c *Client) ListPrintTemplates(ctx context.Context, garageID string) ([]*documentv1.PrintTemplate, error) {
	resp, err := call[documentv1.ListPrintTemplatesResponse](ctx, c, http.MethodGet, garagePath(garageID)+"/print-templates", nil)

	return resp.GetTemplates(), err
}

// CreatePrintTemplate starts a template.
func (c *Client) CreatePrintTemplate(ctx context.Context, garageID string, t *documentv1.PrintTemplate) (*documentv1.PrintTemplate, error) {
	return call[documentv1.PrintTemplate](ctx, c, http.MethodPost, garagePath(garageID)+"/print-templates", t)
}

// UpdatePrintTemplate replaces a template's name and draft.
func (c *Client) UpdatePrintTemplate(
	ctx context.Context, garageID, templateID string, t *documentv1.PrintTemplate,
) (*documentv1.PrintTemplate, error) {
	return call[documentv1.PrintTemplate](ctx, c, http.MethodPut, templatePath(garageID, templateID), t)
}

// PublishPrintTemplate publishes a template's draft.
func (c *Client) PublishPrintTemplate(ctx context.Context, garageID, templateID string) (*documentv1.PrintTemplate, error) {
	return call[documentv1.PrintTemplate](ctx, c, http.MethodPost, templatePath(garageID, templateID)+":publish", nil)
}

// ResetPrintTemplate brings back the built-in template.
func (c *Client) ResetPrintTemplate(ctx context.Context, garageID, templateID string) (*documentv1.PrintTemplate, error) {
	return call[documentv1.PrintTemplate](ctx, c, http.MethodPost, templatePath(garageID, templateID)+":reset", nil)
}

// PreviewPrintTemplate renders a layout with sample data: a PDF or a PNG,
// with its content type.
func (c *Client) PreviewPrintTemplate(
	ctx context.Context, garageID string, t documentv1.DocumentType, paper documentv1.PaperSize, layout *documentv1.PrintLayout,
) (string, []byte, error) {
	return c.downloadWith(ctx, http.MethodPost, garagePath(garageID)+"/print-templates:preview",
		&documentv1.PreviewPrintTemplateRequest{DocumentType: t, PaperSize: paper, Layout: layout})
}

// GetDefaultPrintLayout returns a layout close to the built-in template.
func (c *Client) GetDefaultPrintLayout(
	ctx context.Context, garageID string, t documentv1.DocumentType, paper documentv1.PaperSize,
) (*documentv1.PrintLayout, error) {
	path := garagePath(garageID) + "/print-templates:default"
	query := url.Values{"documentType": {t.String()}, "paperSize": {paper.String()}}

	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}

	return call[documentv1.PrintLayout](ctx, c, http.MethodGet, path, nil)
}
