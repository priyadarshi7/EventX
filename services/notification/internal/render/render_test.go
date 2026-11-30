package render

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRupees_IndianGrouping(t *testing.T) {
	for in, want := range map[int64]string{0: "₹0", 50000: "₹500", 180000: "₹1,800", 12345600: "₹1,23,456", 150050: "₹1,500.50", 999: "₹9.99"} {
		require.Equal(t, want, rupees(in), "%d paise", in)
	}
}

func TestConfirmed_ContentAndTimeInIST(t *testing.T) {
	subj, text, html, err := Confirmed(Ticket{
		OrderID: "0acb055f-152f-4806-aa4c-ed629527840d", Name: "Asha", Title: "Chai & Chaos", Venue: "PVR Juhu",
		StartsAt: time.Date(2026, 11, 29, 15, 51, 0, 0, time.UTC), Seats: []Seat{{"A4", 30000}, {"A5", 30000}}, TotalPaise: 60000,
	})
	require.NoError(t, err)
	require.Equal(t, "Booking confirmed: Chai & Chaos (0ACB055F)", subj)
	require.Contains(t, text, "Seats:     A4, A5")
	require.Contains(t, text, "Sun, 29 Nov 2026, 9:21 PM IST", "15:51 UTC is 21:21 in India")
	require.Contains(t, html, "₹600")
}

func TestConfirmed_HTMLIsEscaped(t *testing.T) {
	_, _, html, err := Confirmed(Ticket{OrderID: "0acb055f-152f-4806-aa4c-ed629527840d", Name: `<img src=x onerror=alert(1)>`, Title: "<script>x</script>", Venue: "v"})
	require.NoError(t, err)
	require.NotContains(t, html, "<script>")
	require.NotContains(t, html, "<img src=x")
}
