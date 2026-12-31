package sender_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/sender"
)

func TestMockEmailSender_SendEmail(t *testing.T) {
	mock := sender.NewMockEmailSender(nil)

	ctx := context.Background()
	err := mock.SendEmail(ctx, "user@example.com", "Test Subject", "<p>Hello</p>", "Hello")
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	if len(mock.SentMails) != 1 {
		t.Fatalf("expected 1 sent mail, got: %d", len(mock.SentMails))
	}

	record := mock.SentMails[0]
	if record.To != "user@example.com" {
		t.Errorf("expected to user@example.com, got: %s", record.To)
	}
	if record.Subject != "Test Subject" {
		t.Errorf("expected subject 'Test Subject', got: %s", record.Subject)
	}
	if record.HTMLBody != "<p>Hello</p>" {
		t.Errorf("expected HTML body '<p>Hello</p>', got: %s", record.HTMLBody)
	}
	if record.TextBody != "Hello" {
		t.Errorf("expected Text body 'Hello', got: %s", record.TextBody)
	}

	// Verify GetSentMails accessor
	records := mock.GetSentMails()
	if len(records) != 1 || records[0].To != "user@example.com" {
		t.Errorf("unexpected GetSentMails result: %+v", records)
	}
}

func TestMockEmailSender_Reset(t *testing.T) {
	mock := sender.NewMockEmailSender(nil)
	_ = mock.SendEmail(context.Background(), "user@example.com", "Subject", "HTML", "Text")
	if len(mock.SentMails) != 1 {
		t.Fatalf("expected 1 mail before reset")
	}

	mock.Reset()
	if len(mock.SentMails) != 0 {
		t.Fatalf("expected 0 mails after reset, got: %d", len(mock.SentMails))
	}
	if len(mock.GetSentMails()) != 0 {
		t.Fatalf("expected 0 mails from GetSentMails after reset")
	}
}

func TestMockEmailSender_SimulateError(t *testing.T) {
	mock := sender.NewMockEmailSender(nil)
	expectedErr := errors.New("simulated network failure")
	mock.SetSimulateError(expectedErr)

	err := mock.SendEmail(context.Background(), "user@example.com", "Subject", "HTML", "Text")
	if !errors.Is(err, expectedErr) {
		t.Fatalf("expected simulated error, got: %v", err)
	}
	if len(mock.SentMails) != 0 {
		t.Fatalf("expected 0 sent mails on error, got: %d", len(mock.SentMails))
	}
}

func TestMockEmailSender_Concurrency(t *testing.T) {
	mock := sender.NewMockEmailSender(nil)
	const count = 50
	var wg sync.WaitGroup
	wg.Add(count)

	for i := 0; i < count; i++ {
		go func(idx int) {
			defer wg.Done()
			_ = mock.SendEmail(context.Background(), fmt.Sprintf("user%d@example.com", idx), "Test", "HTML", "Text")
		}(i)
	}
	wg.Wait()

	sent := mock.GetSentMails()
	if len(sent) != count {
		t.Fatalf("expected %d sent mails under concurrency, got: %d", count, len(sent))
	}
}

func TestSMTPEmailSender_NeverContactsAServerForInvalidDomain(t *testing.T) {
	server, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	host, port, _ := net.SplitHostPort(server.Addr().String())
	dialed := make(chan struct{}, 1)
	go func() {
		if conn, err := server.Accept(); err == nil {
			_ = conn.Close()
			dialed <- struct{}{}
		}
	}()
	s := sender.NewSMTPEmailSender(host, port, "", "", "no-reply@zentrix.com", "Zentrix", nil)
	if err := s.SendEmail(context.Background(), "client.x@Unclaimed.INVALID\r\n", "s", "h", "t"); !errors.Is(err, sender.ErrRecipientRefused) {
		t.Fatalf("err = %v", err)
	}
	select {
	case <-dialed:
		t.Fatal("the mail server was contacted")
	default:
	}
}

func TestSMTPEmailSender_EmptyRecipient(t *testing.T) {
	smtpSender := sender.NewSMTPEmailSender("localhost", "25", "user", "pass", "no-reply@zentrix.com", "Zentrix", nil)

	testCases := []struct {
		name string
		to   string
	}{
		{"empty string", ""},
		{"whitespace only", "   "},
		{"newline only", "\r\n"},
		{"whitespace and newlines", "  \n\r  "},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			err := smtpSender.SendEmail(context.Background(), tc.to, "Subject", "<p>Hello</p>", "Hello")
			if err == nil {
				t.Fatalf("expected error for empty recipient, got nil")
			}
			if !strings.Contains(err.Error(), "recipient email address cannot be empty") {
				t.Errorf("unexpected error message: %v", err)
			}
		})
	}
}

func TestSMTPEmailSender_DialFailure(t *testing.T) {
	smtpSender := sender.NewSMTPEmailSender("127.0.0.1", "59999", "user", "pass", "no-reply@zentrix.com", "Zentrix", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	err := smtpSender.SendEmail(ctx, "target@example.com", "Subject", "<p>Hello</p>", "Hello")
	if err == nil {
		t.Fatalf("expected dial error, got nil")
	}
	if !strings.Contains(err.Error(), "failed to dial SMTP server") {
		t.Errorf("expected 'failed to dial SMTP server' error, got: %v", err)
	}
}

func TestSMTPEmailSender_ContextCancelled(t *testing.T) {
	smtpSender := sender.NewSMTPEmailSender("127.0.0.1", "59999", "user", "pass", "no-reply@zentrix.com", "Zentrix", nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancel immediately

	err := smtpSender.SendEmail(ctx, "target@example.com", "Subject", "<p>Hello</p>", "Hello")
	if err == nil {
		t.Fatalf("expected context cancellation error, got nil")
	}
}

func TestSMTPEmailSender_SuccessWithMockSMTPServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen on local port: %v", err)
	}
	defer ln.Close()

	host, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("failed to split host port: %v", err)
	}

	var receivedMessage bytes.Buffer
	serverErrCh := make(chan error, 1)

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			serverErrCh <- err
			return
		}
		defer conn.Close()

		reader := bufio.NewReader(conn)
		writer := bufio.NewWriter(conn)

		writer.WriteString("220 127.0.0.1 Simple Mail Service Ready\r\n")
		writer.Flush()

		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				break
			}
			trimmed := strings.TrimRight(line, "\r\n")
			upper := strings.ToUpper(trimmed)

			if strings.HasPrefix(upper, "EHLO") || strings.HasPrefix(upper, "HELO") {
				writer.WriteString("250-127.0.0.1\r\n250 AUTH PLAIN\r\n")
				writer.Flush()
			} else if strings.HasPrefix(upper, "AUTH PLAIN") {
				writer.WriteString("235 2.7.0 Authentication successful\r\n")
				writer.Flush()
			} else if strings.HasPrefix(upper, "MAIL FROM:") {
				writer.WriteString("250 2.1.0 Ok\r\n")
				writer.Flush()
			} else if strings.HasPrefix(upper, "RCPT TO:") {
				writer.WriteString("250 2.1.5 Ok\r\n")
				writer.Flush()
			} else if upper == "DATA" {
				writer.WriteString("354 Start mail input; end with <CRLF>.<CRLF>\r\n")
				writer.Flush()
				for {
					dataLine, err := reader.ReadString('\n')
					if err != nil {
						break
					}
					if strings.TrimRight(dataLine, "\r\n") == "." {
						break
					}
					receivedMessage.WriteString(dataLine)
				}
				writer.WriteString("250 2.0.0 OK: message queued\r\n")
				writer.Flush()
			} else if upper == "QUIT" {
				writer.WriteString("221 2.0.0 Bye\r\n")
				writer.Flush()
				break
			} else {
				writer.WriteString("500 Unrecognized command\r\n")
				writer.Flush()
			}
		}
		serverErrCh <- nil
	}()

	smtpSender := sender.NewSMTPEmailSender(host, port, "testuser", "testpass", "no-reply@zentrix.com", "Zentrix Alert", nil)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err = smtpSender.SendEmail(ctx, "trader@example.com", "OTP Code 123456", "<p>Your OTP is 123456</p>", "Your OTP is 123456")
	if err != nil {
		t.Fatalf("expected successful send, got error: %v", err)
	}

	if serverErr := <-serverErrCh; serverErr != nil {
		t.Fatalf("mock SMTP server encountered error: %v", serverErr)
	}

	msg := receivedMessage.String()
	if !strings.Contains(msg, "From: \"Zentrix Alert\" <no-reply@zentrix.com>") {
		t.Errorf("expected From header, got: %s", msg)
	}
	if !strings.Contains(msg, "To: trader@example.com") {
		t.Errorf("expected To header, got: %s", msg)
	}
	if !strings.Contains(msg, "Subject: OTP Code 123456") {
		t.Errorf("expected Subject header, got: %s", msg)
	}
	if !strings.Contains(msg, "multipart/alternative") {
		t.Errorf("expected multipart/alternative Content-Type, got: %s", msg)
	}
	if !strings.Contains(msg, "<p>Your OTP is 123456</p>") {
		t.Errorf("expected HTML body part, got: %s", msg)
	}
	if !strings.Contains(msg, "Your OTP is 123456") {
		t.Errorf("expected Plain text body part, got: %s", msg)
	}
}

func TestSMTPEmailSender_AuthFailure(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen on local port: %v", err)
	}
	defer ln.Close()

	host, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("failed to split host port: %v", err)
	}

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		reader := bufio.NewReader(conn)
		writer := bufio.NewWriter(conn)

		writer.WriteString("220 127.0.0.1 Simple Mail Service Ready\r\n")
		writer.Flush()

		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				break
			}
			upper := strings.ToUpper(strings.TrimRight(line, "\r\n"))
			if strings.HasPrefix(upper, "EHLO") || strings.HasPrefix(upper, "HELO") {
				writer.WriteString("250-127.0.0.1\r\n250 AUTH PLAIN\r\n")
				writer.Flush()
			} else if strings.HasPrefix(upper, "AUTH PLAIN") {
				writer.WriteString("535 5.7.8 Authentication credentials invalid\r\n")
				writer.Flush()
				break
			} else if upper == "QUIT" {
				writer.WriteString("221 2.0.0 Bye\r\n")
				writer.Flush()
				break
			}
		}
	}()

	smtpSender := sender.NewSMTPEmailSender(host, port, "wronguser", "wrongpass", "no-reply@zentrix.com", "Zentrix", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	err = smtpSender.SendEmail(ctx, "trader@example.com", "Subject", "<p>Hello</p>", "Hello")
	if err == nil {
		t.Fatalf("expected SMTP auth error, got nil")
	}
	if !strings.Contains(err.Error(), "SMTP auth failed") {
		t.Errorf("expected 'SMTP auth failed' error, got: %v", err)
	}
}

func TestSMTPEmailSender_RcptRejected(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen on local port: %v", err)
	}
	defer ln.Close()

	host, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("failed to split host port: %v", err)
	}

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		reader := bufio.NewReader(conn)
		writer := bufio.NewWriter(conn)

		writer.WriteString("220 127.0.0.1 Simple Mail Service Ready\r\n")
		writer.Flush()

		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				break
			}
			upper := strings.ToUpper(strings.TrimRight(line, "\r\n"))
			if strings.HasPrefix(upper, "EHLO") || strings.HasPrefix(upper, "HELO") {
				writer.WriteString("250-127.0.0.1\r\n250 HELP\r\n")
				writer.Flush()
			} else if strings.HasPrefix(upper, "MAIL FROM:") {
				writer.WriteString("250 2.1.0 Ok\r\n")
				writer.Flush()
			} else if strings.HasPrefix(upper, "RCPT TO:") {
				writer.WriteString("550 5.1.1 User unknown\r\n")
				writer.Flush()
				break
			} else if upper == "QUIT" {
				writer.WriteString("221 2.0.0 Bye\r\n")
				writer.Flush()
				break
			}
		}
	}()

	smtpSender := sender.NewSMTPEmailSender(host, port, "", "", "no-reply@zentrix.com", "Zentrix", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	err = smtpSender.SendEmail(ctx, "invalid-user@example.com", "Subject", "<p>Hello</p>", "Hello")
	if err == nil {
		t.Fatalf("expected Rcpt rejection error, got nil")
	}
	if !strings.Contains(err.Error(), "SMTP Rcpt command failed") {
		t.Errorf("expected 'SMTP Rcpt command failed' error, got: %v", err)
	}
}
