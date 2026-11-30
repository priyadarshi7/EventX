// Package render turns an order into the words and markup of an email.
package render

import (
	"bytes"
	"fmt"
	"html/template"
	"strings"
	"time"
)

type Seat struct {
	Label      string
	PricePaise int
}

type Ticket struct {
	OrderID    string
	Name       string
	Title      string
	Venue      string
	StartsAt   time.Time
	Seats      []Seat
	TotalPaise int64
}

// ist: customers read times in India Standard Time whatever the server's zone is.
var ist = func() *time.Location {
	if l, err := time.LoadLocation("Asia/Kolkata"); err == nil {
		return l
	}
	return time.FixedZone("IST", 5*3600+1800)
}()

// Reference is the short code a customer can quote and a venue can look up.
func Reference(orderID string) string {
	return strings.ToUpper(strings.ReplaceAll(orderID, "-", ""))[:8]
}

func rupees(paise int64) string {
	r, p := paise/100, paise%100
	s := fmt.Sprintf("%d", r)
	// Indian digit grouping: 1,23,456
	if len(s) > 3 {
		head, tail := s[:len(s)-3], s[len(s)-3:]
		var parts []string
		for len(head) > 2 {
			parts = append([]string{head[len(head)-2:]}, parts...)
			head = head[:len(head)-2]
		}
		if head != "" {
			parts = append([]string{head}, parts...)
		}
		s = strings.Join(append(parts, tail), ",")
	}
	if p != 0 {
		return fmt.Sprintf("₹%s.%02d", s, p)
	}
	return "₹" + s
}

type view struct {
	Ticket
	Ref, When, Total, SeatList string
}

func newView(t Ticket) view {
	labels := make([]string, len(t.Seats))
	for i, s := range t.Seats {
		labels[i] = s.Label
	}
	return view{
		Ticket: t, Ref: Reference(t.OrderID),
		When:     t.StartsAt.In(ist).Format("Mon, 2 Jan 2006, 3:04 PM IST"),
		Total:    rupees(t.TotalPaise),
		SeatList: strings.Join(labels, ", "),
	}
}

var htmlTmpl = template.Must(template.New("ticket").Parse(`<!doctype html>
<html><body style="font-family:Arial,sans-serif;color:#18181b;max-width:520px;margin:auto">
<h2 style="margin-bottom:4px">Your booking is confirmed</h2>
<p style="margin-top:0;color:#52525b">Hi {{.Name}}, payment received. Show this reference at the venue.</p>
<div style="border:1px solid #d4d4d8;border-radius:8px;padding:16px">
  <p style="font-size:22px;letter-spacing:2px;margin:0 0 12px"><strong>{{.Ref}}</strong></p>
  <p style="margin:4px 0"><strong>{{.Title}}</strong></p>
  <p style="margin:4px 0">{{.Venue}}</p>
  <p style="margin:4px 0">{{.When}}</p>
  <p style="margin:12px 0 4px"><strong>Seats:</strong> {{.SeatList}}</p>
  <p style="margin:4px 0"><strong>Total paid:</strong> {{.Total}}</p>
</div>
<p style="color:#71717a;font-size:12px">Order {{.OrderID}}. This is an automated message.</p>
</body></html>`))

// Confirmed renders the e-ticket / receipt. html/template escapes every value, so an
// event title like "<script>" or a hostile name cannot alter the markup.
func Confirmed(t Ticket) (subject, text, html string, err error) {
	v := newView(t)
	var h bytes.Buffer
	if err := htmlTmpl.Execute(&h, v); err != nil {
		return "", "", "", err
	}
	subject = fmt.Sprintf("Booking confirmed: %s (%s)", t.Title, v.Ref)
	text = fmt.Sprintf(`Hi %s,

Your booking is confirmed. Show this reference at the venue.

Reference: %s
Event:     %s
Venue:     %s
When:      %s
Seats:     %s
Total paid: %s

Order %s
`, t.Name, v.Ref, t.Title, t.Venue, v.When, v.SeatList, v.Total, t.OrderID)
	return subject, text, h.String(), nil
}
