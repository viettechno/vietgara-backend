package mail

import (
	"bytes"
	"embed"
	"fmt"
	htmltemplate "html/template"
	"strings"
	texttemplate "text/template"
)

// Template names.
const (
	TemplateEmailVerification        = "email_verification"
	TemplatePasswordReset            = "password_reset"
	TemplateCustomerLink             = "customer_link"
	TemplateStaffInvitation          = "staff_invitation"
	TemplatePlatformStaffInvitation  = "platform_staff_invitation"
	TemplateQuoteReadyForApproval    = "quote_ready_for_approval"
	TemplateRegistrationConfirmation = "registration_confirmation"
	TemplateSubscriptionExpiringSoon = "subscription_expiring_soon"
	TemplateSubscriptionPastDue      = "subscription_past_due"
	TemplateSubscriptionSuspended    = "subscription_suspended"
	TemplatePaymentSubmitted         = "plan_payment_submitted"
	TemplatePaymentApproved          = "plan_payment_approved"
	TemplatePaymentRejected          = "plan_payment_rejected"
	TemplatePaymentReviewReminder    = "payment_review_reminder"
	TemplateSupportGrantRequested    = "support_grant_requested"
	TemplateSupportGrantOpened       = "support_grant_opened"
	TemplateSupportGrantAnswered     = "support_grant_answered"
	TemplateVehicleReady             = "vehicle_ready"
	TemplatePaymentReceived          = "payment_received"
	TemplateSettlementReceipt        = "settlement_receipt"
	TemplateQuoteDecided             = "quote_decided"
	TemplateSettlementPaid           = "settlement_paid"
	TemplateLowStock                 = "low_stock"
	TemplatePaymentReminder          = "payment_reminder"
	TemplatePurchaseOrder            = "purchase_order"
	TemplateDataRequestConfirmation  = "data_request_confirmation"
	TemplateDataRequestView          = "data_request_view"
	TemplateBookingCode              = "booking_code"
	TemplateBookingReceived          = "booking_received"
	TemplateBookingConfirmed         = "booking_confirmed"
	TemplateBookingRejected          = "booking_rejected"
	TemplateBookingNewStaff          = "booking_new_staff"
	TemplateBookingRescheduled       = "booking_rescheduled"
	TemplateBookingCancelled         = "booking_cancelled"
	TemplateBookingReminder          = "booking_reminder"
	TemplateBookingCancelledStaff    = "booking_cancelled_staff"
)

// Supported locales; Vietnamese is the default.
const (
	LocaleVI = "vi"
	LocaleEN = "en"
)

//go:embed templates
var templateFS embed.FS

// LogoURL is the brand mark shown above every HTML e-mail. It is served by the
// public website (its touch icon; keep the file there), so a mail client loads
// it without signing in. The alt text is empty: the name stands beside it, so
// a client that blocks images shows the name once.
const LogoURL = "https://www.vietgara.vn/icon-512.png"

// brandHeader opens the HTML body of every e-mail: the mark and the name.
const brandHeader = `<table role="presentation" cellpadding="0" cellspacing="0" border="0" style="margin:0 0 16px 0">` +
	`<tr><td style="padding:0 8px 0 0;vertical-align:middle">` +
	`<img src="` + LogoURL + `" width="36" height="36" alt="" style="display:block;border:0">` +
	`</td><td style="vertical-align:middle;font-family:Arial,sans-serif;font-size:20px;font-weight:700">VietGara</td></tr></table>`

// Render builds a message from the template name in locale (falling back to
// Vietnamese) with data, addressed to toEmail/toName.
func Render(name, locale, toEmail, toName string, data any) (Message, error) {
	if locale != LocaleEN {
		locale = LocaleVI
	}

	raw, err := templateFS.ReadFile("templates/" + locale + "/" + name + ".tmpl")
	if err != nil {
		return Message{}, fmt.Errorf("mail: unknown template %s/%s: %w", locale, name, err)
	}

	return renderRaw(name, string(raw), toEmail, toName, data)
}

// renderRaw builds a message from the template source raw.
func renderRaw(name, raw, toEmail, toName string, data any) (Message, error) {
	text, err := texttemplate.New(name).Option("missingkey=error").Parse(raw)
	if err != nil {
		return Message{}, fmt.Errorf("mail: parse %s: %w", name, err)
	}

	html, err := htmltemplate.New(name).Option("missingkey=error").Parse(raw)
	if err != nil {
		return Message{}, fmt.Errorf("mail: parse %s: %w", name, err)
	}

	msg := Message{ToEmail: toEmail, ToName: toName, Tag: name}

	for _, part := range []struct {
		block string
		dst   *string
		exec  func(*bytes.Buffer) error
	}{
		{"subject", &msg.Subject, func(b *bytes.Buffer) error { return text.ExecuteTemplate(b, "subject", data) }},
		{"text", &msg.Text, func(b *bytes.Buffer) error { return text.ExecuteTemplate(b, "text", data) }},
		{"html", &msg.HTML, func(b *bytes.Buffer) error { return html.ExecuteTemplate(b, "html", data) }},
	} {
		var b bytes.Buffer
		if err := part.exec(&b); err != nil {
			return Message{}, fmt.Errorf("mail: render %s %s: %w", name, part.block, err)
		}

		*part.dst = strings.TrimSpace(b.String())
	}

	// An empty HTML part stays empty, so Send still refuses a message with
	// nothing in it.
	if msg.HTML != "" {
		msg.HTML = brandHeader + "\n" + msg.HTML
	}

	return msg, nil
}
