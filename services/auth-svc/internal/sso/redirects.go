package sso

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/netguard"
)

const (
	codePlaceholder = "{code}"
	// probeCode stands in for a tenant code while the template is checked.
	probeCode = "zentrix-probe"
)

// boundRedirect matches "code=https://host/path"; a plain URL never matches because of its colon.
var boundRedirect = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9_-]*)=(.+)$`)

// redirects is the callback allowlist.
type redirects struct {
	// owned maps a tenant code to its callbacks; "" holds those of every tenant without its own entry.
	owned map[string][]string
	// template gives each tenant without its own entry a callback on its own origin; empty turns that off.
	template string
}

// parseRedirects refuses two owners on one origin: the frontend keeps the login ticket per origin,
// so sharing it would let a response from one broker be redeemed at another. With a template nothing may be
// shared, so the entries without a code belong to defaultOwner.
func parseRedirects(entries []string, template, defaultOwner string) (redirects, error) {
	r := redirects{owned: map[string][]string{}, template: strings.TrimSpace(template)}
	if r.template == "" {
		defaultOwner = ""
	}
	before, after, err := r.templateOrigin()
	if err != nil {
		return redirects{}, err
	}
	originOwner := map[string]string{}
	for _, entry := range entries {
		owner, uri := strings.ToLower(strings.TrimSpace(defaultOwner)), strings.TrimSpace(entry)
		if m := boundRedirect.FindStringSubmatch(uri); m != nil {
			owner, uri = strings.ToLower(m[1]), strings.TrimSpace(m[2])
		}
		if r.template != "" && owner == "" {
			return redirects{}, fmt.Errorf("sso redirect %q needs an owner (code=url, or a default tenant) next to a tenant template", entry)
		}
		origin, err := originOf(uri)
		if err != nil {
			return redirects{}, err
		}
		if prev, ok := originOwner[origin]; ok && prev != owner {
			return redirects{}, fmt.Errorf("sso redirects of different tenants share the origin %s", origin)
		}
		if r.template != "" {
			if code, ok := between(origin, before, after); ok && code != owner {
				return redirects{}, fmt.Errorf("sso redirect %q is on the origin the template gives to tenant %q", entry, code)
			}
		}
		originOwner[origin] = owner
		r.owned[owner] = append(r.owned[owner], uri)
	}
	return r, nil
}

// templateOrigin returns the parts of the template's origin around the tenant code.
func (r redirects) templateOrigin() (before, after string, err error) {
	if r.template == "" {
		return "", "", nil
	}
	if strings.Count(r.template, codePlaceholder) != 1 {
		return "", "", fmt.Errorf("sso tenant redirect %q must contain %s once", r.template, codePlaceholder)
	}
	origin, err := originOf(strings.Replace(r.template, codePlaceholder, probeCode, 1))
	if err != nil {
		return "", "", err
	}
	before, after, ok := strings.Cut(origin, probeCode)
	if !ok {
		return "", "", errors.New("sso tenant redirect must have " + codePlaceholder + " in its host: tenants may not share an origin")
	}
	return before, after, nil
}

func originOf(uri string) (string, error) {
	u, err := url.Parse(uri)
	if err != nil {
		return "", fmt.Errorf("sso redirect %q must be an absolute http(s) URL", uri)
	}
	origin, err := netguard.Origin(u)
	if err != nil {
		return "", fmt.Errorf("sso redirect %q %w", uri, err)
	}
	return origin, nil
}

func between(s, before, after string) (string, bool) {
	rest, ok := strings.CutPrefix(s, before)
	if !ok {
		return "", false
	}
	return strings.CutSuffix(rest, after)
}

func (r redirects) callbacks(code string) []string {
	code = strings.ToLower(code)
	if own := r.owned[code]; len(own) > 0 {
		return own
	}
	if r.template != "" {
		return []string{strings.Replace(r.template, codePlaceholder, code, 1)}
	}
	return r.owned[""]
}

func (r redirects) allows(code, uri string) bool {
	return slices.Contains(r.callbacks(code), uri)
}

// shares reports whether code uses the callbacks of every tenant without its own.
func (r redirects) shares(code string) bool {
	return r.template == "" && len(r.owned[strings.ToLower(code)]) == 0
}

// Callbacks returns the callback URLs code may use, which its provider has to register. Never nil.
func (c *Client) Callbacks(code string) []string {
	return append([]string{}, c.redirects.callbacks(code)...)
}

// SharedWith returns the active tenants that would use the same callback as code.
func (c *Client) SharedWith(code string, active []string) []string {
	if !c.redirects.shares(code) {
		return nil
	}
	var others []string
	for _, a := range active {
		if !strings.EqualFold(a, code) && c.redirects.shares(a) {
			others = append(others, a)
		}
	}
	return others
}
