package usecase

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/viettechno/vietgara-backend/internal/document/design"
	"github.com/viettechno/vietgara-backend/internal/document/printmodel"
	"github.com/viettechno/vietgara-backend/internal/document/render"
	"github.com/viettechno/vietgara-backend/pkg/apperror"
	"github.com/viettechno/vietgara-backend/pkg/issuer"
)

// The garage's own templates (FR-DOC-09, Release 13.2): a layout of blocks
// per document type and paper size. The draft is edited freely; publishing
// makes an immutable version that new prints and exports use while the
// template is active. A document printed before keeps the template of its
// first print on that paper, built-in or the garage's.

// Template store errors.
var (
	ErrTemplateNotFound = errors.New("document: print template not found")
	// ErrTemplateTaken is a second template of a document type and paper.
	ErrTemplateTaken = errors.New("document: the garage has a template of that document on that paper")

	errTemplatesNotWired = errors.New("the print template store is not set")
	// errDesignGone means a print log row names a garage's version the use
	// case cannot read: the store is not wired.
	errDesignGone = errors.New("document: the print log names a garage's template, but no template store is set")
)

// PrintTemplate is a garage's template.
type PrintTemplate struct {
	ID    string
	Type  printmodel.DocumentType
	Paper printmodel.Paper
	Name  string
	Draft design.Layout
	// PublishedVersion is the newest version, 0 before the first publish;
	// PublishedAt is when it was published.
	PublishedVersion int
	PublishedAt      time.Time
	// Active says that new prints use the newest version.
	Active bool
	// DraftChanged says that the draft is not the newest version.
	DraftChanged         bool
	CreatedAt, UpdatedAt time.Time
}

// TemplateVersion is a published layout.
type TemplateVersion struct {
	ID      string
	Version int
	Layout  design.Layout
}

// TemplateStore keeps the garage's templates; implemented by
// repository.PostgresTemplateStore, in the request's garage transaction.
type TemplateStore interface {
	ListTemplates(ctx context.Context, garageID string) ([]PrintTemplate, error)
	// Template reads one template; ErrTemplateNotFound.
	Template(ctx context.Context, garageID, id string) (PrintTemplate, error)
	// CreateTemplate returns ErrTemplateTaken for a second template of a type
	// and paper.
	CreateTemplate(ctx context.Context, garageID string, t PrintTemplate) (PrintTemplate, error)
	// UpdateTemplate replaces the name and the draft; ErrTemplateNotFound.
	UpdateTemplate(ctx context.Context, garageID, id, name string, draft design.Layout) (PrintTemplate, error)
	// PublishTemplate copies the draft into the next version and makes it
	// active; ErrTemplateNotFound.
	PublishTemplate(ctx context.Context, garageID, id string) (PrintTemplate, error)
	// ResetTemplate makes no version active; ErrTemplateNotFound.
	ResetTemplate(ctx context.Context, garageID, id string) (PrintTemplate, error)
	// ActiveVersion is the version new prints of a type on a paper use;
	// false when the garage has none active.
	ActiveVersion(ctx context.Context, garageID string, t printmodel.DocumentType, paper printmodel.Paper) (TemplateVersion, bool, error)
	// Version reads a version by id; ErrTemplateNotFound.
	Version(ctx context.Context, garageID, id string) (TemplateVersion, error)
}

// WithTemplates sets the store of the garage's templates and returns uc.
func (uc *DocumentUseCase) WithTemplates(s TemplateStore) *DocumentUseCase {
	uc.Templates = s

	return uc
}

func (uc *DocumentUseCase) templates() (TemplateStore, error) {
	if uc.Templates == nil {
		return nil, apperror.Internal("print templates", errTemplatesNotWired)
	}

	return uc.Templates, nil
}

// PrintTemplates lists the garage's templates.
func (uc *DocumentUseCase) PrintTemplates(ctx context.Context, garageID string) ([]PrintTemplate, error) {
	s, err := uc.templates()
	if err != nil {
		return nil, err
	}

	list, err := s.ListTemplates(ctx, garageID)
	if err != nil {
		return nil, apperror.Internal("list print templates", err)
	}

	return list, nil
}

// CreatePrintTemplate starts a template; it prints nothing until published.
func (uc *DocumentUseCase) CreatePrintTemplate(ctx context.Context, garageID string, t PrintTemplate) (PrintTemplate, error) {
	s, err := uc.templates()
	if err != nil {
		return PrintTemplate{}, err
	}

	if !design.Supported(t.Type, t.Paper) {
		return PrintTemplate{}, apperror.Validation("template", apperror.IssueInvalid, "this document has no template of the garage's on that paper")
	}

	t.Name = strings.TrimSpace(t.Name)
	if err := checkTemplate(t.Type, t.Name, t.Draft); err != nil {
		return PrintTemplate{}, err
	}

	created, err := s.CreateTemplate(ctx, garageID, t)
	if err != nil {
		return PrintTemplate{}, templateError("create print template", err)
	}

	return created, nil
}

// UpdatePrintTemplate replaces the name and the draft of a template.
func (uc *DocumentUseCase) UpdatePrintTemplate(ctx context.Context, garageID, id string, t PrintTemplate) (PrintTemplate, error) {
	s, err := uc.templates()
	if err != nil {
		return PrintTemplate{}, err
	}

	current, err := s.Template(ctx, garageID, id)
	if err != nil {
		return PrintTemplate{}, templateError("read print template", err)
	}

	t.Name = strings.TrimSpace(t.Name)
	if err := checkTemplate(current.Type, t.Name, t.Draft); err != nil {
		return PrintTemplate{}, err
	}

	updated, err := s.UpdateTemplate(ctx, garageID, id, t.Name, t.Draft)
	if err != nil {
		return PrintTemplate{}, templateError("update print template", err)
	}

	return updated, nil
}

// PublishPrintTemplate publishes the draft as a new version.
func (uc *DocumentUseCase) PublishPrintTemplate(ctx context.Context, garageID, id string) (PrintTemplate, error) {
	s, err := uc.templates()
	if err != nil {
		return PrintTemplate{}, err
	}

	// A draft saved under older rules is checked again: a version never
	// changes once published.
	current, err := s.Template(ctx, garageID, id)
	if err != nil {
		return PrintTemplate{}, templateError("read print template", err)
	}

	if err := checkTemplate(current.Type, current.Name, current.Draft); err != nil {
		return PrintTemplate{}, err
	}

	published, err := s.PublishTemplate(ctx, garageID, id)
	if err != nil {
		return PrintTemplate{}, templateError("publish print template", err)
	}

	return published, nil
}

// ResetPrintTemplate brings back the built-in template for new prints.
func (uc *DocumentUseCase) ResetPrintTemplate(ctx context.Context, garageID, id string) (PrintTemplate, error) {
	s, err := uc.templates()
	if err != nil {
		return PrintTemplate{}, err
	}

	reset, err := s.ResetTemplate(ctx, garageID, id)
	if err != nil {
		return PrintTemplate{}, templateError("reset print template", err)
	}

	return reset, nil
}

// DefaultPrintLayout is a layout close to the built-in template.
func DefaultPrintLayout(t printmodel.DocumentType, paper printmodel.Paper) (design.Layout, error) {
	if !design.Supported(t, paper) {
		return design.Layout{}, apperror.Validation("documentType", apperror.IssueInvalid, "this document has no template of the garage's on that paper")
	}

	return design.Default(t, paper), nil
}

// PreviewPrintTemplate renders a layout with sample data and the garage's
// letterhead: a PDF for a page, a PNG for a roll. Nothing is stored.
func (uc *DocumentUseCase) PreviewPrintTemplate(
	ctx context.Context, garageID string, t printmodel.DocumentType, paper printmodel.Paper, layout design.Layout,
) ([]byte, string, error) {
	if !design.Supported(t, paper) {
		return nil, "", apperror.Validation("documentType", apperror.IssueInvalid, "this document has no template of the garage's on that paper")
	}

	if err := layout.Validate(t); err != nil {
		return nil, "", err
	}

	garage, err := uc.letterhead(ctx, garageID, issuer.Issuer{})
	if err != nil {
		return nil, "", err
	}

	m := sampleModel(t, garage)

	if paper.IsRoll() {
		data, err := render.PreviewRoll(m, paper, layout)
		if err != nil {
			return nil, "", apperror.Internal("preview print template", err)
		}

		return data, "image/png", nil
	}

	data, err := render.Designed(t, paper, "", 1, layout).Render(m, false)
	if err != nil {
		return nil, "", apperror.Internal("preview print template", err)
	}

	return data, "application/pdf", nil
}

func checkTemplate(t printmodel.DocumentType, name string, draft design.Layout) error {
	if n := utf8.RuneCountInString(name); n == 0 || n > 60 || strings.ContainsFunc(name, unicode.IsControl) {
		return apperror.Validation("name", apperror.IssueInvalid, "a template's name is 1 to 60 characters, without control characters")
	}

	return draft.Validate(t)
}

func templateError(op string, err error) error {
	switch {
	case errors.Is(err, ErrTemplateNotFound):
		return apperror.New(apperror.CodeNotFound, "print template not found")
	case errors.Is(err, ErrTemplateTaken):
		return apperror.New(apperror.CodeAlreadyExists, "the garage has a template of that document on that paper")
	default:
		return apperror.Internal(op, err)
	}
}

// designedTemplate is the garage's template a document prints with, when
// it has one: the version of its first print on that paper, or, for a first
// print, the active version.
func (uc *DocumentUseCase) designedTemplate(
	ctx context.Context, garageID string, t printmodel.DocumentType, paper printmodel.Paper, state PrintState,
) (render.Template, bool, error) {
	if uc.Templates == nil {
		if state.FirstDesignID != "" {
			return render.Template{}, false, apperror.Internal("find template", errDesignGone)
		}

		return render.Template{}, false, nil
	}

	if state.FirstVersion > 0 && state.FirstDesignID == "" {
		return render.Template{}, false, nil
	}

	if state.FirstDesignID != "" {
		v, err := uc.Templates.Version(ctx, garageID, state.FirstDesignID)
		if err != nil {
			return render.Template{}, false, apperror.Internal("read print template version", err)
		}

		return render.Designed(t, paper, v.ID, v.Version, v.Layout), true, nil
	}

	if !design.Supported(t, paper) {
		return render.Template{}, false, nil
	}

	v, ok, err := uc.Templates.ActiveVersion(ctx, garageID, t, paper)
	if err != nil || !ok {
		if err != nil {
			err = apperror.Internal("read print template", err)
		}

		return render.Template{}, false, err
	}

	return render.Designed(t, paper, v.ID, v.Version, v.Layout), true, nil
}

// sampleModel is the document a preview prints: made-up data under the
// garage's real letterhead.
func sampleModel(t printmodel.DocumentType, garage printmodel.GarageHeader) printmodel.Model {
	if t == printmodel.TypePaymentVoucher {
		return printmodel.PaymentVoucher{
			Garage: garage, Number: "PT-0001", Date: "29/11/2026", PayerName: "Nguyễn Văn An",
			PayerAddress: "12 Lê Lợi, Quận 1, TP. Hồ Chí Minh", Reason: "Thanh toán sửa chữa xe 51A-123.45",
			Amount: 1850000, Method: "Tiền mặt", SettlementNumber: "QT-0001", CollectorName: "Trần Thị Bình",
		}
	}

	return printmodel.Quote{
		Garage: garage, Number: "BG-0001", Status: "sent", CustomerName: "Nguyễn Văn An", VehiclePlate: "51A-123.45",
		BillTo: printmodel.BillTo{Name: "Công ty TNHH Vận tải An Phát", TaxID: "0312345678", Address: "12 Lê Lợi, Quận 1, TP. Hồ Chí Minh"},
		Notes:  "Báo giá có hiệu lực 7 ngày.",
		Lines: []printmodel.DocumentLine{
			{Description: "Thay dầu động cơ 5W-30", Quantity: "4", UnitPrice: 250000, LineTotal: 1000000},
			{Description: "Lọc dầu", Quantity: "1", UnitPrice: 150000, LineTotal: 150000},
			{Description: "Công bảo dưỡng định kỳ", Quantity: "1", UnitPrice: 700000, LineTotal: 700000},
		},
		TotalAmount: 1850000,
	}
}
