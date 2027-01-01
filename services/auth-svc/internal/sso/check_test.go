package sso

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCheck(t *testing.T) {
	idp := newFakeIdP(t)
	client := newTestClient(t)
	valid := Tenant{Code: "exness", Issuer: idp.issuer(), ClientID: testClientID, ClientSecret: testClientSecret}

	// tokenProvider publishes valid discovery and leaves the token endpoint to handler.
	tokenProvider := func(handler http.HandlerFunc) string {
		var srv *httptest.Server
		mux := http.NewServeMux()
		mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{"issuer": srv.URL, "authorization_endpoint": srv.URL + "/a",
				"token_endpoint": srv.URL + "/token", "jwks_uri": srv.URL + "/jwks"})
		})
		mux.HandleFunc("/token", handler)
		srv = httptest.NewServer(mux)
		t.Cleanup(srv.Close)
		return srv.URL
	}
	refuse := func(w http.ResponseWriter, status int, code string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
	}
	basicOnly := tokenProvider(func(w http.ResponseWriter, r *http.Request) {
		if _, _, ok := r.BasicAuth(); ok {
			refuse(w, http.StatusBadRequest, "invalid_grant")
			return
		}
		refuse(w, http.StatusUnauthorized, "invalid_client")
	})
	formOnly := tokenProvider(func(w http.ResponseWriter, r *http.Request) {
		if r.PostFormValue("client_id") == testClientID {
			refuse(w, http.StatusBadRequest, "invalid_grant")
			return
		}
		refuse(w, http.StatusUnauthorized, "invalid_client")
	})
	unclear := tokenProvider(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "busy", http.StatusServiceUnavailable) })
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	noDiscovery := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(noDiscovery.Close)

	with := func(change func(*Tenant)) Tenant { c := valid; change(&c); return c }
	for name, tc := range map[string]struct {
		tenant Tenant
		want   CheckResult
	}{
		"valid client":          {valid, CheckOK},
		"wrong secret":          {with(func(c *Tenant) { c.ClientSecret = "wrong" }), CheckClientRejected},
		"wrong client id":       {with(func(c *Tenant) { c.ClientID = "other" }), CheckClientRejected},
		"secret only in header": {with(func(c *Tenant) { c.Issuer = basicOnly }), CheckOK},
		"secret only in form":   {with(func(c *Tenant) { c.Issuer = formOnly }), CheckOK},
		"token endpoint down":   {with(func(c *Tenant) { c.Issuer = unclear }), CheckClientUnverified},
		"issuer with a slash":   {with(func(c *Tenant) { c.Issuer += "/" }), CheckBadDiscovery},
		"no discovery":          {with(func(c *Tenant) { c.Issuer = noDiscovery.URL }), CheckBadDiscovery},
		"nothing listening":     {with(func(c *Tenant) { c.Issuer = closed.URL }), CheckUnreachable},
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := client.Check(context.Background(), tc.tenant); got != tc.want {
				t.Fatalf("got %s (%v), want %s", got, err, tc.want)
			}
		})
	}
}
