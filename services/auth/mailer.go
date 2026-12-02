package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/smtp"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Mailer delivers transactional email. Implementations must never log message
// bodies or recipient addresses.
type Mailer interface {
	Send(ctx context.Context, to, subject, body string) error
}

// FileMailer writes development emails as JSON files. It is rejected in
// production by configuration validation.
type FileMailer struct{ dir string }

// NewFileMailer creates the development mail sink.
func NewFileMailer(dir string) (*FileMailer, error) {
	if dir == "" {
		dir = ".mail"
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &FileMailer{dir: dir}, nil
}

type fileMessage struct {
	To      string `json:"to"`
	Subject string `json:"subject"`
	Body    string `json:"body"`
	SentAt  string `json:"sent_at"`
}

func (m *FileMailer) Send(_ context.Context, to, subject, body string) error {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return err
	}
	name := time.Now().UTC().Format("20060102T150405.000Z") + "-" + hex.EncodeToString(b[:]) + ".json"
	payload, err := json.Marshal(fileMessage{To: to, Subject: subject, Body: body, SentAt: time.Now().UTC().Format(time.RFC3339Nano)})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(m.dir, name), payload, 0o600)
}

// NoopMailer discards mail. It is intended for tests only.
type NoopMailer struct{}

func (NoopMailer) Send(context.Context, string, string, string) error { return nil }

// SMTPMailer sends plain-text mail through an SMTP relay.
type SMTPMailer struct {
	addr string
	auth smtp.Auth
	from string
}

// NewSMTPMailer builds an SMTP mailer.
func NewSMTPMailer(addr, username, password, from string) *SMTPMailer {
	var auth smtp.Auth
	if username != "" {
		host := addr
		if i := strings.LastIndex(addr, ":"); i > 0 {
			host = addr[:i]
		}
		auth = smtp.PlainAuth("", username, password, host)
	}
	return &SMTPMailer{addr: addr, auth: auth, from: from}
}

func (m *SMTPMailer) Send(ctx context.Context, to, subject, body string) error {
	if m.addr == "" {
		return fmt.Errorf("SMTP_ADDR kosong")
	}
	done := make(chan error, 1)
	go func() {
		msg := "From: " + m.from + "\r\n" +
			"To: " + to + "\r\n" +
			"Subject: " + subject + "\r\n" +
			"MIME-Version: 1.0\r\n" +
			"Content-Type: text/plain; charset=UTF-8\r\n\r\n" + body
		done <- smtp.SendMail(m.addr, m.auth, m.from, []string{to}, []byte(msg))
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// NewMailer selects the configured transport.
func NewMailer(cfg Config) (Mailer, error) {
	switch strings.ToLower(cfg.MailTransport) {
	case "noop":
		return NoopMailer{}, nil
	case "file":
		return NewFileMailer(cfg.MailDir)
	case "smtp":
		return NewSMTPMailer(cfg.SMTPAddr, cfg.SMTPUsername, cfg.SMTPPassword, cfg.SMTPFrom), nil
	default:
		return nil, fmt.Errorf("MAIL_TRANSPORT tidak dikenal: %s", cfg.MailTransport)
	}
}
