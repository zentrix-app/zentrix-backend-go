package sso

import (
	"context"
	"errors"
	"net/url"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// CheckResult says how far a test of a tenant's SSO settings got.
type CheckResult string

const (
	CheckOK CheckResult = "OK"
	// CheckUnreachable means the issuer gave no answer.
	CheckUnreachable CheckResult = "UNREACHABLE"
	// CheckBadDiscovery means the answer is not a valid discovery document for exactly this issuer.
	CheckBadDiscovery CheckResult = "BAD_DISCOVERY"
	// CheckClientRejected means the provider refused the client id or secret.
	CheckClientRejected CheckResult = "CLIENT_REJECTED"
	// CheckClientUnverified means discovery works but the token endpoint gave no clear answer.
	CheckClientUnverified CheckResult = "CLIENT_UNVERIFIED"
)

const checkTimeout = 15 * time.Second

// Check tests the tenant's settings without signing anybody in. It skips the provider cache, so it sees
// the provider as it is now. The error is the cause behind a result other than CheckOK, for the log only.
func (c *Client) Check(ctx context.Context, tenant Tenant) (CheckResult, error) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	p, err := c.discover(ctx, tenant.Issuer)
	if err != nil {
		if urlErr := (*url.Error)(nil); errors.As(err, &urlErr) {
			return CheckUnreachable, err
		}
		return CheckBadDiscovery, err
	}
	return c.checkClient(ctx, p, tenant)
}

// checkClient redeems a made-up code: a provider that knows the client answers invalid_grant, otherwise invalid_client.
func (c *Client) checkClient(ctx context.Context, p *provider, tenant Tenant) (CheckResult, error) {
	var redirectURI string
	if uris := c.Callbacks(tenant.Code); len(uris) > 0 {
		redirectURI = uris[0]
	}
	cfg := c.oauthConfig(p, tenant, redirectURI)
	ctx = oidc.ClientContext(ctx, c.httpClient)

	// Providers may accept the secret in only one of the two places, and the library's own probing
	// reports just the last refusal, so both are tried here.
	rejected := true
	var errs []error
	for _, style := range []oauth2.AuthStyle{oauth2.AuthStyleInHeader, oauth2.AuthStyleInParams} {
		cfg.Endpoint.AuthStyle = style
		_, err := cfg.Exchange(ctx, randomToken(), oauth2.VerifierOption(oauth2.GenerateVerifier()))
		errs = append(errs, err)
		var refusal *oauth2.RetrieveError
		if !errors.As(err, &refusal) {
			rejected = false
			continue
		}
		switch refusal.ErrorCode {
		case "invalid_grant":
			return CheckOK, nil
		case "invalid_client", "unauthorized_client":
		default:
			rejected = false
		}
	}
	if rejected {
		return CheckClientRejected, errors.Join(errs...)
	}
	return CheckClientUnverified, errors.Join(errs...)
}
