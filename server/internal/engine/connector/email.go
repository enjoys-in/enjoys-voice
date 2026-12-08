package connector

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

type emailConfig struct {
	Host      string `json:"host"`
	Port      int    `json:"port"`
	Secure    *bool  `json:"secure"`
	Username  string `json:"username"`
	Password  string `json:"password"`
	FromEmail string `json:"fromEmail"`
	FromName  string `json:"fromName"`
}

// Email sends plain-text mail through a connector's SMTP server: implicit
// TLS on port 465 (or when secure is set), otherwise STARTTLS when offered.
type Email struct {
	timeout time.Duration
}

func NewEmail(timeout time.Duration) *Email { return &Email{timeout: timeout} }

func (e *Email) Kind() string { return "email" }

func (e *Email) Send(ctx context.Context, raw json.RawMessage, payload any) (any, error) {
	msg, ok := payload.(map[string]string)
	if !ok {
		return nil, errors.New("email: unexpected payload")
	}
	var cfg emailConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("email: bad config: %w", err)
	}
	if cfg.Host == "" {
		return nil, errors.New("email: connector has no SMTP host")
	}
	to, err := mail.ParseAddressList(msg["to"])
	if err != nil || len(to) == 0 {
		return nil, errors.New("email: no valid recipient")
	}
	from := &mail.Address{Name: cfg.FromName, Address: cfg.FromEmail}
	if from.Address == "" {
		from = &mail.Address{Address: cfg.Username}
	}
	if from.Address == "" {
		return nil, errors.New("email: connector has no sender address")
	}
	if strings.ContainsAny(msg["subject"], "\r\n") {
		return nil, errors.New("email: subject contains a line break")
	}

	port := cfg.Port
	if port == 0 {
		port = 587
	}
	implicitTLS := port == 465
	if cfg.Secure != nil {
		implicitTLS = *cfg.Secure
	}
	return nil, e.deliver(ctx, cfg, port, implicitTLS, from, to, build(from, to, msg["subject"], msg["body"]))
}

func (e *Email) deliver(ctx context.Context, cfg emailConfig, port int, implicitTLS bool, from *mail.Address, to []*mail.Address, body []byte) error {
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(port))
	deadline := time.Now().Add(timeoutFor(0, e.timeout))
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	dialer := &net.Dialer{Deadline: deadline}
	tlsConfig := &tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12}

	var conn net.Conn
	var err error
	if implicitTLS {
		conn, err = (&tls.Dialer{NetDialer: dialer, Config: tlsConfig}).DialContext(ctx, "tcp", addr)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return err
	}
	_ = conn.SetDeadline(deadline)
	c, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		conn.Close()
		return err
	}
	defer c.Close()

	if !implicitTLS {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(tlsConfig); err != nil {
				return err
			}
		}
	}
	if cfg.Username != "" {
		// PlainAuth refuses to send credentials over an unencrypted connection.
		if err := c.Auth(smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)); err != nil {
			return err
		}
	}
	if err := c.Mail(from.Address); err != nil {
		return err
	}
	for _, r := range to {
		if err := c.Rcpt(r.Address); err != nil {
			return err
		}
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(body); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

func build(from *mail.Address, to []*mail.Address, subject, text string) []byte {
	if subject == "" {
		subject = "(no subject)"
	}
	recipients := make([]string, len(to))
	for i, r := range to {
		recipients[i] = r.String()
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "From: %s\r\n", from.String())
	fmt.Fprintf(&b, "To: %s\r\n", strings.Join(recipients, ", "))
	fmt.Fprintf(&b, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", subject))
	fmt.Fprintf(&b, "Date: %s\r\n", time.Now().Format(time.RFC1123Z))
	b.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n")
	qp := quotedprintable.NewWriter(&b)
	_, _ = qp.Write([]byte(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\n", "\r\n")))
	_ = qp.Close()
	return b.Bytes()
}
