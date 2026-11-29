package mail

import "net/smtp"

// SetSMTPSendFunc replaces smtp.SendMail in tests.
func (s *SMTPSender) SetSMTPSendFunc(fn func(addr string, a smtp.Auth, from string, to []string, msg []byte) error) {
	s.send = fn
}

// RenderRaw renders a template source, for templates the package does not ship.
func RenderRaw(name, raw string, data any) (Message, error) {
	return renderRaw(name, raw, "a@b.c", "", data)
}
