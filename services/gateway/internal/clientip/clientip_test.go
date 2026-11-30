package clientip

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/require"
)

func req(peer string, xff ...string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = peer
	for _, v := range xff {
		r.Header.Add("X-Forwarded-For", v)
	}
	return r
}

func trusted(t *testing.T, csv string) []netip.Prefix {
	t.Helper()
	n, err := ParseCIDRs(csv)
	require.NoError(t, err)
	return n
}

func TestDirectClientsCannotChooseTheirIdentity(t *testing.T) {
	tr := trusted(t, "10.0.0.0/8")
	// Peer is NOT a proxy of ours: its header is a lie to be ignored.
	require.Equal(t, "203.0.113.9", Resolve(req("203.0.113.9:5555", "1.2.3.4"), tr))
	require.Equal(t, "203.0.113.9", Resolve(req("203.0.113.9:5555", "1.2.3.4"), nil), "no trusted proxies at all")
}

func TestBehindOurProxyTheRealClientIsTheRightmostUntrustedHop(t *testing.T) {
	tr := trusted(t, "10.0.0.0/8, 127.0.0.1")
	// client -> 10.0.0.5 (load balancer) -> 127.0.0.1 (us)
	require.Equal(t, "198.51.100.7", Resolve(req("127.0.0.1:1", "198.51.100.7, 10.0.0.5"), tr))
	require.Equal(t, "198.51.100.7", Resolve(req("10.0.0.5:1", "198.51.100.7"), tr))
}

func TestSpoofedLeftSideOfTheListIsIgnored(t *testing.T) {
	tr := trusted(t, "10.0.0.0/8")
	// The attacker sent "X-Forwarded-For: 1.1.1.1"; our proxy appended the real peer, 198.51.100.7.
	require.Equal(t, "198.51.100.7", Resolve(req("10.0.0.5:1", "1.1.1.1, 198.51.100.7"), tr))
	require.Equal(t, "198.51.100.7", Resolve(req("10.0.0.5:1", "1.1.1.1", "198.51.100.7"), tr), "split across header lines")
}

func TestGarbageInTheChainFallsBackToThePeer(t *testing.T) {
	tr := trusted(t, "10.0.0.0/8")
	require.Equal(t, "10.0.0.5", Resolve(req("10.0.0.5:1", "not-an-ip"), tr))
	require.Equal(t, "10.0.0.5", Resolve(req("10.0.0.5:1"), tr), "no header at all")
}

func TestIPv4MappedAndV6(t *testing.T) {
	tr := trusted(t, "::1")
	require.Equal(t, "2001:db8::7", Resolve(req("[::1]:1", "2001:db8::7"), tr))
	require.Equal(t, "198.51.100.7", Resolve(req("[::1]:1", "::ffff:198.51.100.7"), tr))
}

func TestRateKeyGroupsAnIPv6Household(t *testing.T) {
	require.Equal(t, RateKey("2001:db8:1:2::1"), RateKey("2001:db8:1:2:ffff::9"), "same /64")
	require.NotEqual(t, RateKey("2001:db8:1:2::1"), RateKey("2001:db8:1:3::1"))
	require.Equal(t, "198.51.100.7", RateKey("198.51.100.7"))
}

func TestParseCIDRsRejectsNonsense(t *testing.T) {
	_, err := ParseCIDRs("10.0.0.0/8, banana")
	require.Error(t, err)
}
