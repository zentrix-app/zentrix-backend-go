package sender

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strings"
	"sync"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

// EmailSender defines the contract for sending emails with both HTML and plain text alternatives.
type EmailSender interface {
	SendEmail(ctx context.Context, to, subject, htmlBody, textBody string) error
}

// Address is the visible sender of an email.
type Address struct{ Name, Email string }

// FromSender is an EmailSender that can also send as an address chosen per email.
type FromSender interface {
	EmailSender
	SendEmailFrom(ctx context.Context, from Address, to, subject, htmlBody, textBody string) error
}

// Rejected reports that the mail server refused the email for good, so sending it again cannot duplicate it.
func Rejected(err error) bool {
	var reply *textproto.Error
	return errors.As(err, &reply) && reply.Code >= 500
}

// ErrRecipientRefused marks a mailbox the mail server will never accept, whoever sends to it.
var ErrRecipientRefused = errors.New("recipient refused")

// recipientError keeps refusals for policy reasons (5.7.x, such as relaying denied) retryable: they are about the sender.
func recipientError(err error) error {
	var reply *textproto.Error
	if errors.As(err, &reply) && reply.Code >= 500 && !strings.HasPrefix(reply.Msg, "5.7.") {
		return fmt.Errorf("SMTP Rcpt command failed: %w: %w", ErrRecipientRefused, err)
	}
	return fmt.Errorf("SMTP Rcpt command failed: %w", err)
}

// SentRecord records the details of a sent email in mock/testing environments.
type SentRecord struct {
	From     Address
	To       string
	Subject  string
	HTMLBody string
	TextBody string
}

// MockEmailSender provides an in-memory thread-safe implementation of EmailSender for tests and local dev.
type MockEmailSender struct {
	logger        logger.Logger
	mu            sync.RWMutex
	SentMails     []SentRecord
	SimulateError error
}

// NewMockEmailSender initializes a new MockEmailSender.
func NewMockEmailSender(log logger.Logger) *MockEmailSender {
	return &MockEmailSender{
		logger:    log,
		SentMails: make([]SentRecord, 0),
	}
}

// SendEmail records the email in SentMails and logs the dispatch.
// If SimulateError is configured, it returns the simulated error.
func (s *MockEmailSender) SendEmail(ctx context.Context, to, subject, htmlBody, textBody string) error {
	return s.SendEmailFrom(ctx, Address{}, to, subject, htmlBody, textBody)
}

// SendEmailFrom records the email with the sender it was asked to use.
func (s *MockEmailSender) SendEmailFrom(ctx context.Context, from Address, to, subject, htmlBody, textBody string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.SimulateError != nil {
		return s.SimulateError
	}

	record := SentRecord{
		From:     from,
		To:       to,
		Subject:  subject,
		HTMLBody: htmlBody,
		TextBody: textBody,
	}
	s.SentMails = append(s.SentMails, record)

	if s.logger != nil {
		s.logger.WithContext(ctx).Info("MockEmailSender sent email",
			logger.String("to", to),
		)
	}
	return nil
}

// GetSentMails returns a thread-safe snapshot copy of all sent email records.
func (s *MockEmailSender) GetSentMails() []SentRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()

	copied := make([]SentRecord, len(s.SentMails))
	copy(copied, s.SentMails)
	return copied
}

// Reset clears all recorded sent emails.
func (s *MockEmailSender) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.SentMails = make([]SentRecord, 0)
}

// SetSimulateError configures a simulated error to be returned on subsequent SendEmail calls.
func (s *MockEmailSender) SetSimulateError(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.SimulateError = err
}

// SMTPEmailSender sends real emails via SMTP (e.g. Mailjet, SES, SendGrid) using STARTTLS and MIME multipart.
type SMTPEmailSender struct {
	host      string
	port      string
	user      string
	pass      string
	fromEmail string
	fromName  string
	logger    logger.Logger
}

// NewSMTPEmailSender creates a new SMTPEmailSender instance.
func NewSMTPEmailSender(host, port, user, pass, fromEmail, fromName string, log logger.Logger) *SMTPEmailSender {
	return &SMTPEmailSender{
		host:      host,
		port:      port,
		user:      user,
		pass:      pass,
		fromEmail: fromEmail,
		fromName:  fromName,
		logger:    log,
	}
}

// SendEmail sends as the configured sender.
func (s *SMTPEmailSender) SendEmail(ctx context.Context, to, subject, htmlBody, textBody string) error {
	return s.SendEmailFrom(ctx, Address{Name: s.fromName, Email: s.fromEmail}, to, subject, htmlBody, textBody)
}

func stripLines(v string) string {
	return strings.TrimSpace(strings.NewReplacer("\r", "", "\n", "").Replace(v))
}

const mimeBoundary = "boundary-zentrix-email-part"

// buildMessage encodes headers and bodies, so accents and long lines survive every mail server.
func buildMessage(from Address, to, subject, htmlBody, textBody string) ([]byte, error) {
	var b bytes.Buffer
	sender := mail.Address{Name: from.Name, Address: from.Email}
	fmt.Fprintf(&b, "From: %s\r\nTo: %s\r\nSubject: %s\r\n", sender.String(), to, mime.QEncoding.Encode("utf-8", subject))
	fmt.Fprintf(&b, "Date: %s\r\nMIME-Version: 1.0\r\n", time.Now().UTC().Format(time.RFC1123Z))
	fmt.Fprintf(&b, "Content-Type: multipart/alternative; boundary=\"%s\"\r\n", mimeBoundary)
	for _, part := range []struct{ contentType, body string }{{"text/plain", textBody}, {"text/html", htmlBody}} {
		fmt.Fprintf(&b, "\r\n--%s\r\nContent-Type: %s; charset=\"utf-8\"\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n", mimeBoundary, part.contentType)
		w := quotedprintable.NewWriter(&b)
		if _, err := w.Write([]byte(part.body)); err != nil {
			return nil, err
		}
		if err := w.Close(); err != nil {
			return nil, err
		}
	}
	fmt.Fprintf(&b, "\r\n--%s--\r\n", mimeBoundary)
	return b.Bytes(), nil
}

// SendEmailFrom sends a multipart email (plain text and HTML) over SMTP.
func (s *SMTPEmailSender) SendEmailFrom(ctx context.Context, from Address, to, subject, htmlBody, textBody string) error {
	cleanTo, cleanSubject := stripLines(to), stripLines(subject)
	if cleanTo == "" {
		return fmt.Errorf("recipient email address cannot be empty")
	}
	if contracts.Undeliverable(cleanTo) {
		return fmt.Errorf("%w: %s can never receive email", ErrRecipientRefused, cleanTo)
	}
	from = Address{Name: stripLines(from.Name), Email: stripLines(from.Email)}
	message, err := buildMessage(from, cleanTo, cleanSubject, htmlBody, textBody)
	if err != nil {
		return fmt.Errorf("failed to build email: %w", err)
	}
	addr := net.JoinHostPort(s.host, s.port)

	// Connect to SMTP server with timeout and context cancellation support
	dialer := &net.Dialer{
		Timeout: 10 * time.Second,
	}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("failed to dial SMTP server (%s): %w", addr, err)
	}
	defer conn.Close()

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	}

	client, err := smtp.NewClient(conn, s.host)
	if err != nil {
		return fmt.Errorf("failed to create SMTP client: %w", err)
	}
	defer client.Quit()

	// Use STARTTLS if advertised by server
	if ok, _ := client.Extension("STARTTLS"); ok {
		tlsConfig := &tls.Config{ServerName: s.host}
		if err = client.StartTLS(tlsConfig); err != nil {
			return fmt.Errorf("failed to start TLS: %w", err)
		}
	}

	// Authenticate if credentials are provided
	if s.user != "" {
		auth := smtp.PlainAuth("", s.user, s.pass, s.host)
		if err = client.Auth(auth); err != nil {
			return fmt.Errorf("SMTP auth failed: %w", err)
		}
	}

	if err = client.Mail(from.Email); err != nil {
		return fmt.Errorf("SMTP Mail command failed: %w", err)
	}

	if err = client.Rcpt(cleanTo); err != nil {
		return recipientError(err)
	}

	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("SMTP Data command failed: %w", err)
	}
	if _, err = w.Write(message); err != nil {
		return fmt.Errorf("failed to write email body: %w", err)
	}
	if err = w.Close(); err != nil {
		return fmt.Errorf("failed to close data writer: %w", err)
	}

	// The subject is never logged: admins may put the one-time code in it.
	if s.logger != nil {
		s.logger.WithContext(ctx).Info("email dispatched successfully via SMTP")
	}
	return nil
}
