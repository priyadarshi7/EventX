package mail

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/smtp"
	"net/textproto"
	"time"
)

// SMTP sends through any SMTP server. For Gmail: Host smtp.gmail.com, Port 587 (STARTTLS),
// User = the Gmail address, Password = a 16-character APP PASSWORD (needs 2-step
// verification on the Google account; the normal account password is refused).
type SMTP struct {
	Host, Port, User, Password, From, FromName string
	Timeout                                    time.Duration
}

func (s SMTP) Send(ctx context.Context, m Message) error {
	if err := validAddress(m.To); err != nil {
		return err
	}
	body, err := s.build(m)
	if err != nil {
		return err
	}
	timeout := s.Timeout
	if timeout == 0 {
		timeout = 20 * time.Second
	}
	dctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	d := net.Dialer{}
	conn, err := d.DialContext(dctx, "tcp", net.JoinHostPort(s.Host, s.Port))
	if err != nil {
		return fmt.Errorf("smtp dial: %w", err)
	}
	if dl, ok := dctx.Deadline(); ok {
		_ = conn.SetDeadline(dl) // the whole conversation, not just the connect
	}
	c, err := smtp.NewClient(conn, s.Host)
	if err != nil {
		conn.Close()
		return fmt.Errorf("smtp greeting: %w", err)
	}
	defer c.Close()
	if ok, _ := c.Extension("STARTTLS"); ok {
		// Verified against the real host name: no silent downgrade to an unauthenticated peer.
		if err := c.StartTLS(&tls.Config{ServerName: s.Host, MinVersion: tls.VersionTLS12}); err != nil {
			return fmt.Errorf("smtp starttls: %w", err)
		}
	}
	if s.User != "" {
		// PlainAuth itself refuses to send the password over an unencrypted connection.
		if err := c.Auth(smtp.PlainAuth("", s.User, s.Password, s.Host)); err != nil {
			return fmt.Errorf("smtp auth (check the app password): %w", err)
		}
	}
	if err := c.Mail(s.From); err != nil {
		return classify(err)
	}
	if err := c.Rcpt(m.To); err != nil {
		return classify(err)
	}
	w, err := c.Data()
	if err != nil {
		return classify(err)
	}
	if _, err := w.Write(body); err != nil {
		return classify(err)
	}
	if err := w.Close(); err != nil {
		return classify(err)
	}
	return c.Quit()
}

// classify: 55x means "this recipient/message will never be accepted"; everything else
// (4xx, network, timeouts) is worth retrying.
func classify(err error) error {
	var te *textproto.Error
	if errors.As(err, &te) && te.Code >= 550 && te.Code <= 554 {
		return fmt.Errorf("%w: %v", ErrPermanent, err)
	}
	return err
}

func (s SMTP) build(m Message) ([]byte, error) {
	var buf bytes.Buffer
	addr := func(name, email string) string {
		if name == "" {
			return email
		}
		return mime.QEncoding.Encode("utf-8", cleanHeader(name)) + " <" + email + ">"
	}
	h := func(k, v string) { fmt.Fprintf(&buf, "%s: %s\r\n", k, v) }
	h("From", addr(s.FromName, s.From))
	h("To", addr(m.ToName, m.To))
	h("Subject", mime.QEncoding.Encode("utf-8", cleanHeader(m.Subject)))
	h("Date", time.Now().Format(time.RFC1123Z))
	if m.MessageID != "" {
		h("Message-ID", "<"+cleanHeader(m.MessageID)+"@eventx>")
	}
	h("MIME-Version", "1.0")

	mw := multipart.NewWriter(&buf)
	h("Content-Type", `multipart/alternative; boundary="`+mw.Boundary()+`"`)
	buf.WriteString("\r\n")
	for _, part := range []struct{ typ, body string }{{"text/plain", m.Text}, {"text/html", m.HTML}} {
		if part.body == "" {
			continue
		}
		pw, err := mw.CreatePart(textproto.MIMEHeader{
			"Content-Type":              {part.typ + "; charset=utf-8"},
			"Content-Transfer-Encoding": {"quoted-printable"},
		})
		if err != nil {
			return nil, err
		}
		qp := quotedprintable.NewWriter(pw)
		if _, err := qp.Write([]byte(part.body)); err != nil {
			return nil, err
		}
		if err := qp.Close(); err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
