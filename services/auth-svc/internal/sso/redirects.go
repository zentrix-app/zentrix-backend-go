package sso

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/netguard"
)

// boundRedirect matches "code=https://host/path"; a plain URL never matches because of its colon.
var boundRedirect = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9_-]*)=(.+)$`)

// redirects is the callback allowlist. The key is the owning tenant code, or "" for tenants without their own entry.
type redirects map[string][]string

// parseRedirects refuses two owners on one origin: the frontend keeps the login ticket per origin,
// so sharing it would let a response from one broker be redeemed at another.
func parseRedirects(entries []string) (redirects, error) {
	r, originOwner := redirects{}, map[string]string{}
	for _, entry := range entries {
		owner, uri := "", strings.TrimSpace(entry)
		if m := boundRedirect.FindStringSubmatch(uri); m != nil {
			owner, uri = strings.ToLower(m[1]), strings.TrimSpace(m[2])
		}
		u, err := url.Parse(uri)
		if err != nil {
			return nil, fmt.Errorf("sso redirect %q must be an absolute http(s) URL", entry)
		}
		origin, err := netguard.Origin(u)
		if err != nil {
			return nil, fmt.Errorf("sso redirect %q %w", entry, err)
		}
		if prev, ok := originOwner[origin]; ok && prev != owner {
			return nil, fmt.Errorf("sso redirects of different tenants share the origin %s", origin)
		}
		originOwner[origin] = owner
		r[owner] = append(r[owner], uri)
	}
	return r, nil
}

func (r redirects) allows(code, uri string) bool {
	return slices.Contains(r[r.owner(code)], uri)
}

func (r redirects) owner(code string) string {
	code = strings.ToLower(code)
	if len(r[code]) == 0 {
		return ""
	}
	return code
}

// Callbacks returns the callback URLs code may use, which its provider has to register. Never nil.
func (c *Client) Callbacks(code string) []string {
	return append([]string{}, c.redirects[c.redirects.owner(code)]...)
}

// SharedWith returns the active tenants that would use the same callback as code.
func (c *Client) SharedWith(code string, active []string) []string {
	if c.redirects.owner(code) != "" {
		return nil
	}
	var others []string
	for _, a := range active {
		if !strings.EqualFold(a, code) && c.redirects.owner(a) == "" {
			others = append(others, a)
		}
	}
	return others
}
