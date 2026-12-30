package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/smtp"
	"strings"
	"time"
)

// smtpMailer sends email OTPs via standard SMTP (Gmail, Fastmail, Postmark, Mailgun, etc.)
// so self-hosted users do not depend on AWS SES.
type smtpMailer struct {
	host   string
	port   int
	user   string
	pass   string
	from   string
	useTLS bool
}

func newSMTPMailer(host string, port int, user, pass, from string, useTLS bool) (*smtpMailer, error) {
	if strings.TrimSpace(host) == "" || strings.TrimSpace(from) == "" {
		return nil, fmt.Errorf("SMTP host and sender address are required")
	}
	if port <= 0 {
		port = 587
	}
	return &smtpMailer{
		host:   strings.TrimSpace(host),
		port:   port,
		user:   strings.TrimSpace(user),
		pass:   pass,
		from:   strings.TrimSpace(from),
		useTLS: useTLS,
	}, nil
}

func (m *smtpMailer) sendOTP(ctx context.Context, to, code string, ttl time.Duration) error {
	addr := fmt.Sprintf("%s:%d", m.host, m.port)
	msg := strings.Join([]string{
		"From: " + m.from,
		"To: " + to,
		"Subject: Your Fusion Photos sign-in code",
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=UTF-8",
		"",
		fmt.Sprintf("Your Fusion Photos sign-in code is %s.\r\n\r\nIt expires in %d minutes and can be used once.", code, int(ttl.Minutes())),
	}, "\r\n")

	dialer := &net.Dialer{Timeout: 15 * time.Second}
	var conn net.Conn
	var err error
	if m.useTLS || m.port == 465 {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, &tls.Config{ServerName: m.host})
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("smtp connect: %w", err)
	}
	client, err := smtp.NewClient(conn, m.host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("smtp client: %w", err)
	}
	defer client.Close()

	if !m.useTLS && m.port != 465 {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(&tls.Config{ServerName: m.host}); err != nil {
				return fmt.Errorf("smtp starttls: %w", err)
			}
		}
	}
	if m.user != "" {
		auth := smtp.PlainAuth("", m.user, m.pass, m.host)
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("smtp auth: %w", err)
		}
	}
	if err := client.Mail(m.from); err != nil {
		return fmt.Errorf("smtp MAIL FROM: %w", err)
	}
	if err := client.Rcpt(to); err != nil {
		return fmt.Errorf("smtp RCPT TO: %w", err)
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("smtp DATA: %w", err)
	}
	if _, err := w.Write([]byte(msg)); err != nil {
		_ = w.Close()
		return fmt.Errorf("smtp write: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("smtp close: %w", err)
	}
	return client.Quit()
}
