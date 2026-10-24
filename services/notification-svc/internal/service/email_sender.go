package service

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/smtp"
	"strings"
	"sync"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

type EmailSender interface {
	SendEmail(ctx context.Context, to, subject, htmlBody, textBody string) error
}

// MockEmailSender logs sending and stores sent emails in-memory for testing.
type MockEmailSender struct {
	logger    logger.Logger
	mu        sync.RWMutex
	SentMails []SentRecord
}

type SentRecord struct {
	To       string
	Subject  string
	HTMLBody string
	TextBody string
}

func NewMockEmailSender(log logger.Logger) *MockEmailSender {
	return &MockEmailSender{
		logger:    log,
		SentMails: make([]SentRecord, 0),
	}
}

func (s *MockEmailSender) SendEmail(ctx context.Context, to, subject, htmlBody, textBody string) error {
	s.mu.Lock()
	s.SentMails = append(s.SentMails, SentRecord{
		To:       to,
		Subject:  subject,
		HTMLBody: htmlBody,
		TextBody: textBody,
	})
	s.mu.Unlock()

	if s.logger != nil {
		s.logger.Info("MockEmailSender sent email",
			logger.String("to", to),
			logger.String("subject", subject),
			logger.String("preview", textBody),
		)
	}
	return nil
}

// SMTPEmailSender sends real emails via SMTP (e.g. Mailjet, SES, Sendgrid).
type SMTPEmailSender struct {
	host      string
	port      string
	user      string
	pass      string
	fromEmail string
	fromName  string
	logger    logger.Logger
}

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

func (s *SMTPEmailSender) SendEmail(ctx context.Context, to, subject, htmlBody, textBody string) error {
	cleanTo := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(to, "\r", ""), "\n", ""))
	if cleanTo == "" {
		return fmt.Errorf("recipient email address cannot be empty")
	}
	cleanSubject := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(subject, "\r", ""), "\n", ""))

	addr := net.JoinHostPort(s.host, s.port)
	boundary := "boundary-zentrix-email-part"

	header := make(map[string]string)
	header["From"] = fmt.Sprintf("%s <%s>", s.fromName, s.fromEmail)
	header["To"] = cleanTo
	header["Subject"] = cleanSubject
	header["MIME-Version"] = "1.0"
	header["Content-Type"] = fmt.Sprintf("multipart/alternative; boundary=\"%s\"", boundary)

	var message string
	for k, v := range header {
		message += fmt.Sprintf("%s: %s\r\n", k, v)
	}
	message += "\r\n"
	// Plain text part
	message += fmt.Sprintf("--%s\r\n", boundary)
	message += "Content-Type: text/plain; charset=\"utf-8\"\r\n\r\n"
	message += textBody + "\r\n\r\n"
	// HTML part
	message += fmt.Sprintf("--%s\r\n", boundary)
	message += "Content-Type: text/html; charset=\"utf-8\"\r\n\r\n"
	message += htmlBody + "\r\n\r\n"
	message += fmt.Sprintf("--%s--", boundary)

	auth := smtp.PlainAuth("", s.user, s.pass, s.host)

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

	// Use STARTTLS if available
	if ok, _ := client.Extension("STARTTLS"); ok {
		tlsConfig := &tls.Config{ServerName: s.host}
		if err = client.StartTLS(tlsConfig); err != nil {
			return fmt.Errorf("failed to start TLS: %w", err)
		}
	}

	if err = client.Auth(auth); err != nil {
		return fmt.Errorf("SMTP auth failed: %w", err)
	}

	if err = client.Mail(s.fromEmail); err != nil {
		return fmt.Errorf("SMTP Mail command failed: %w", err)
	}

	if err = client.Rcpt(to); err != nil {
		return fmt.Errorf("SMTP Rcpt command failed: %w", err)
	}

	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("SMTP Data command failed: %w", err)
	}
	if _, err = w.Write([]byte(message)); err != nil {
		return fmt.Errorf("failed to write email body: %w", err)
	}
	if err = w.Close(); err != nil {
		return fmt.Errorf("failed to close data writer: %w", err)
	}

	if s.logger != nil {
		s.logger.Info("email dispatched successfully via SMTP",
			logger.String("to", to),
			logger.String("subject", subject),
		)
	}
	return nil
}
