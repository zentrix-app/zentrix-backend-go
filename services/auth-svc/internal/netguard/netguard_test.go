package netguard

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

type fakeResolver struct {
	addrs []netip.Addr
	err   error
}

func (f fakeResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return f.addrs, f.err
}

func TestIsPublic(t *testing.T) {
	for ip, want := range map[string]bool{
		"8.8.8.8": true, "2606:4700:4700::1111": true,
		"127.0.0.1": false, "10.0.0.1": false, "172.16.5.4": false, "192.168.1.1": false,
		"169.254.169.254": false, "100.100.100.200": false, "0.0.0.0": false, "255.255.255.255": false,
		"224.0.0.1": false, "::1": false, "::": false, "fe80::1": false, "fd00::1": false,
		"::ffff:127.0.0.1": false, "::ffff:10.0.0.1": false, "64:ff9b::7f00:1": false, "2002:7f00:1::": false,
	} {
		if got := IsPublic(netip.MustParseAddr(ip)); got != want {
			t.Errorf("IsPublic(%s) = %v, want %v", ip, got, want)
		}
	}
}

func TestCheckURL(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://sso.exness.com": true, "https://sso.exness.com/realms/a?x=1": true, "https://8.8.8.8/x": true,
		"http://sso.exness.com": false, "ftp://sso.exness.com": false, "https://": false, "sso.exness.com": false, "": false,
		"https://user:pw@sso.exness.com": false, "https://sso.exness.com/#f": false,
		"https://localhost": false, "https://a.localhost": false, "https://redis-staging": false, "https://db.internal": false,
		"https://127.0.0.1": false, "https://[::1]:8443": false, "https://169.254.169.254/latest": false, "https://10.1.2.3": false,
		"https://127.1": false, "https://2130706433": false, "https://0x7f.0.0.1": false, "https://localhost.": false,
		"https://xn--finbroker-6jf.com": true, "https://fİnbroker.com": false, "https://f%C4%B0nbroker.com": false, "https://broKer.com": false,
	} {
		if _, err := CheckURL(raw, false); (err == nil) != want {
			t.Errorf("CheckURL(%q) err = %v, want ok=%v", raw, err, want)
		}
	}
	for _, raw := range []string{"http://localhost:9100", "http://127.0.0.1:9100", "https://sso.exness.com"} {
		if _, err := CheckURL(raw, true); err != nil {
			t.Errorf("local CheckURL(%q): %v", raw, err)
		}
	}
	for _, private := range []bool{false, true} {
		if _, err := CheckURL("https://fİnbroker.com", private); err == nil || !strings.Contains(err.Error(), "punycode") {
			t.Errorf("allowPrivate=%v: %v", private, err)
		}
	}
}

// Two URLs may share an origin only when the HTTP client dials the same address for both.
func TestOriginMatchesWhatTheClientDials(t *testing.T) {
	dialed := func(raw string) string {
		var addr string
		c := &http.Client{Transport: &http.Transport{DialContext: func(_ context.Context, _, a string) (net.Conn, error) {
			addr = a
			return nil, errors.New("stop")
		}}}
		if res, err := c.Get(raw); err == nil {
			_ = res.Body.Close()
		}
		if ap, err := netip.ParseAddrPort(addr); err == nil {
			return ap.String()
		}
		return strings.ToLower(addr) // DNS ignores ASCII case.
	}
	for raw, want := range map[string]string{
		"https://finbroker.com":           "https://finbroker.com:443",
		"https://FINBROKER.com:443/x?y=1": "https://finbroker.com:443",
		"http://finbroker.com:":           "http://finbroker.com:80",
		"https://finbroker.com:8443":      "https://finbroker.com:8443",
		"https://finbroker.com.":          "https://finbroker.com.:443",
		"https://XN--finbroker-6jf.com":   "https://xn--finbroker-6jf.com:443",
		"https://[2606:4700:0::1111]":     "https://[2606:4700::1111]:443",
		"https://fİnbroker.com":           "",
		"https://f%C4%B0nbroker.com":      "",
		"https://finｂroker.com":           "",
		"https://finbroker。com":           "",
		"https://fin­broker.com":          "",
		"https://finbroker.com:0443":      "",
		"https://finbroker.com:99999":     "",
		"https://fin broker.com":          "",
		"ftp://finbroker.com":             "",
		"//finbroker.com":                 "",
		"https:finbroker.com":             "",
	} {
		u, err := url.Parse(raw)
		if err != nil {
			if want != "" {
				t.Errorf("parse %q: %v", raw, err)
			}
			continue
		}
		got, err := Origin(u)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("Origin(%q) = %q, %v; want %q", raw, got, err, want)
		}
		if want != "" && dialed(raw) != dialed(want) {
			t.Errorf("%q dials %q but its origin dials %q", raw, dialed(raw), dialed(want))
		}
	}
	if a := dialed("https://fİnbroker.com"); a != "xn--finbroker-6jf.com:443" {
		t.Errorf("the client dials %q, so the attack in this test is out of date", a)
	}
}

func TestCheckPublicURLResolves(t *testing.T) {
	ctx := context.Background()
	private := fakeResolver{addrs: []netip.Addr{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("10.0.0.5")}}
	if err := CheckPublicURL(ctx, private, "https://evil.example.com", false); err == nil {
		t.Error("host resolving to a private address was accepted")
	}
	if err := CheckPublicURL(ctx, fakeResolver{addrs: []netip.Addr{netip.MustParseAddr("8.8.8.8")}}, "https://ok.example.com", false); err != nil {
		t.Error(err)
	}
	if err := CheckPublicURL(ctx, fakeResolver{err: errors.New("no such host")}, "https://later.example.com", false); err != nil {
		t.Error(err)
	}
}

func TestHTTPClientBlocksLoopback(t *testing.T) {
	hit := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	defer srv.Close()

	if _, err := NewHTTPClient(time.Second, false).Get(srv.URL); !errors.Is(err, ErrBlockedAddress) || hit {
		t.Fatalf("want ErrBlockedAddress, got %v (hit=%v)", err, hit)
	}
	resp, err := NewHTTPClient(time.Second, true).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
}
