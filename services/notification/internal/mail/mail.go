// Package mail sends email. The rest of the service depends only on Mailer, so the
// provider (Gmail today, SES or SendGrid later) is one swappable file.
package mail

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
)

// Message is one email. MessageID makes a duplicate send recognisable to the receiving
// server and to a human reading headers: we use the event id.
type Message struct {
	To        string
	ToName    string
	Subject   string
	Text      string
	HTML      string
	MessageID string
}

// ErrPermanent marks a failure that retrying cannot fix (the address does not exist).
// Anything else is assumed temporary, so a flaky network never silently drops a ticket.
var ErrPermanent = errors.New("permanent mail failure")

type Mailer interface {
	Send(ctx context.Context, m Message) error
}

// Log writes the email to the log instead of sending it: development without credentials.
type Log struct{}

func (Log) Send(_ context.Context, m Message) error {
	slog.Info("email (log only, not sent)", "to", m.To, "subject", m.Subject, "message_id", m.MessageID, "text", m.Text)
	return nil
}

// header values must never contain line breaks: a name like "x\r\nBcc: victim@x" would
// otherwise inject extra headers (and turn us into a spam relay).
func cleanHeader(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == 0 {
			return ' '
		}
		return r
	}, s)
}

func validAddress(a string) error {
	if a == "" || strings.ContainsAny(a, "\r\n<>,;\" ") || !strings.Contains(a, "@") {
		return fmt.Errorf("%w: invalid recipient address", ErrPermanent)
	}
	return nil
}
