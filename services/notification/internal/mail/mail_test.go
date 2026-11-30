package mail

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBuild_HeadersCannotBeInjected(t *testing.T) {
	s := SMTP{From: "noreply@eventx.dev", FromName: "eventX"}
	raw, err := s.build(Message{
		To: "a@b.dev", ToName: "Eve\r\nBcc: victim@x.dev", Subject: "Your\r\nBcc: victim@x.dev ticket",
		Text: "hi", HTML: "<p>hi</p>", MessageID: "evt-1",
	})
	require.NoError(t, err)
	head, _, _ := strings.Cut(string(raw), "\r\n\r\n")
	for _, line := range strings.Split(head, "\r\n") {
		require.False(t, strings.HasPrefix(strings.ToLower(line), "bcc:"), "an injected header line: %q", line)
	}
	require.Contains(t, head, "Message-ID: <evt-1@eventx>")
	require.Contains(t, head, "multipart/alternative")
}

func TestBuild_NonASCIIIsEncoded(t *testing.T) {
	raw, err := SMTP{From: "n@e.dev"}.build(Message{To: "a@b.dev", Subject: "टिकट ₹1,800", Text: "सीट A1", HTML: "<p>सीट</p>"})
	require.NoError(t, err)
	for _, b := range raw {
		require.Less(t, b, byte(128), "the wire format must stay 7-bit")
	}
}

func TestSend_BadRecipientIsPermanentAndNeverDials(t *testing.T) {
	for _, to := range []string{"", "nobody", "a@b.dev\r\nRCPT TO:<x@y>", "a b@c.dev", "<a@b.dev>"} {
		err := SMTP{Host: "127.0.0.1", Port: "1"}.Send(context.Background(), Message{To: to})
		require.ErrorIs(t, err, ErrPermanent, "%q", to)
	}
}
