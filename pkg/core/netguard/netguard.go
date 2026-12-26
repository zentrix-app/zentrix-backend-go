// Package netguard keeps admin-supplied URLs from pointing the server at internal hosts.
package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	lookupTimeout = 3 * time.Second
	dialTimeout   = 5 * time.Second
	maxRedirects  = 5
)

// ErrBlockedAddress is returned when a connection would reach a non-public address.
var ErrBlockedAddress = errors.New("address is not public")

// blockedPrefixes are non-public ranges that netip's own predicates do not cover.
var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	// IPv6 ranges that embed an IPv4 address, plus documentation and site-local.
	netip.MustParsePrefix("::/96"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2001::/32"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("fec0::/10"),
}

// IsPublic reports whether ip is a normal internet address.
func IsPublic(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("")
	if !ip.IsValid() || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, p := range blockedPrefixes {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// Resolver looks up host addresses; *net.Resolver satisfies it.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// CheckURL validates the text of raw without touching the network; allowPrivate also permits http and internal hosts.
func CheckURL(raw string, allowPrivate bool) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.Opaque != "" {
		return nil, errors.New("must be an absolute URL")
	}
	if _, err := normalHost(u.Hostname()); err != nil {
		return nil, err
	}
	if u.User != nil || u.Fragment != "" {
		return nil, errors.New("must not contain credentials or a fragment")
	}
	if u.Scheme != "https" && (!allowPrivate || u.Scheme != "http") {
		return nil, errors.New("must use https")
	}
	if allowPrivate {
		return u, nil
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if ip, err := netip.ParseAddr(host); err == nil {
		if !IsPublic(ip) {
			return nil, errors.New("must not point to a private or local address")
		}
		return u, nil
	}
	labels := strings.Split(host, ".")
	last := labels[len(labels)-1]
	// A numeric last label is a shorthand IPv4 form such as 127.1 or 0x7f.0.0.1.
	if len(labels) < 2 || last == "" || (last[0] >= '0' && last[0] <= '9') {
		return nil, errors.New("must use a full public domain name")
	}
	switch last {
	case "localhost", "local", "internal", "lan", "home", "intranet":
		return nil, errors.New("must not point to a private or local address")
	}
	return u, nil
}

// normalHost returns host exactly as it is dialled, and refuses spellings that could mean another host.
func normalHost(host string) (string, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.String(), nil
	}
	b := []byte(host)
	for i, c := range b {
		switch {
		case c >= 0x80:
			// The HTTP client would convert this to an xn-- name that looks different from the text checked here.
			return "", errors.New("must use an ASCII host name; enter international domains in punycode (xn--...)")
		case c >= 'A' && c <= 'Z':
			b[i] = c + 'a' - 'A'
		case (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != '.' && c != '_':
			return "", errors.New("has an invalid host name")
		}
	}
	return string(b), nil
}

// Origin returns the scheme, host and port that u connects to, or an error when they are not unambiguous.
func Origin(u *url.URL) (string, error) {
	port := map[string]string{"https": "443", "http": "80"}[u.Scheme]
	if port == "" || u.Opaque != "" || u.Hostname() == "" {
		return "", errors.New("must be an absolute http(s) URL")
	}
	host, err := normalHost(u.Hostname())
	if err != nil {
		return "", err
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.ParseUint(p, 10, 16); err != nil || n == 0 || strconv.FormatUint(n, 10) != p {
			return "", errors.New("has an invalid port")
		}
		port = p
	}
	return u.Scheme + "://" + net.JoinHostPort(host, port), nil
}

// CheckPublicURL is CheckURL plus a DNS check; an unresolvable host passes because the dialer checks again.
func CheckPublicURL(ctx context.Context, r Resolver, raw string, allowPrivate bool) error {
	u, err := CheckURL(raw, allowPrivate)
	if err != nil || allowPrivate {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	addrs, err := r.LookupNetIP(ctx, "ip", u.Hostname())
	if err != nil {
		return nil
	}
	for _, ip := range addrs {
		if !IsPublic(ip) {
			return errors.New("must not point to a private or local address")
		}
	}
	return nil
}

// NewHTTPClient returns a client that, unless allowPrivate, only connects to public addresses over https.
func NewHTTPClient(timeout time.Duration, allowPrivate bool) *http.Client {
	if allowPrivate {
		return &http.Client{Timeout: timeout}
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	// A proxy would connect on our behalf and bypass the address check.
	transport.Proxy = nil
	transport.DialContext = (&net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second, Control: controlPublic}).DialContext
	return &http.Client{Timeout: timeout, Transport: transport, CheckRedirect: checkRedirect}
}

// controlPublic runs after DNS resolution, so a rebinding host is caught too.
func controlPublic(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || !IsPublic(ap.Addr()) {
		return fmt.Errorf("%w: %s", ErrBlockedAddress, address)
	}
	return nil
}

func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return errors.New("too many redirects")
	}
	if req.URL.Scheme != "https" {
		return errors.New("redirect to a non-https URL refused")
	}
	return nil
}
