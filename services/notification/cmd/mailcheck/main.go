// mailcheck sends ONE test email from the configured SMTP account to itself, so the
// credentials can be verified without placing an order:
//
//	python scripts/run_service.py mailcheck
package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/priyadarshi7/eventx/services/notification/internal/mail"
)

func main() {
	user := os.Getenv("SMTP_USER")
	m := mail.SMTP{
		Host: os.Getenv("SMTP_HOST"), Port: os.Getenv("SMTP_PORT"), User: user,
		Password: strings.Join(strings.Fields(os.Getenv("SMTP_PASSWORD")), ""),
		From:     os.Getenv("SMTP_FROM"), FromName: "eventX",
	}
	if m.Host == "" || user == "" {
		fmt.Println("SMTP_HOST / SMTP_USER are not set")
		os.Exit(1)
	}
	if m.Port == "" {
		m.Port = "587"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err := m.Send(ctx, mail.Message{
		To: user, ToName: "eventX test", Subject: "eventX mail check",
		Text: "If you can read this, eventX can send email through your SMTP account.",
		HTML: "<p>If you can read this, <strong>eventX</strong> can send email through your SMTP account.</p>", MessageID: "mailcheck",
	})
	if err != nil {
		fmt.Println("FAILED:", err)
		os.Exit(1)
	}
	fmt.Println("sent: check the inbox of", user)
}
