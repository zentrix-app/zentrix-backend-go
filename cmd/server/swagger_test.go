package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	pathParam = regexp.MustCompile(`\{([^}]+)\}`)
	flowImage = regexp.MustCompile(`\]\((flows/[^)]+\.svg)\)`)
)

// Adding, renaming or removing a route fails here until its annotation is updated and `make swagger` is run.
func TestSwagger_MatchesRoutesAndServesFlows(t *testing.T) {
	pool, err := pgxpool.New(context.Background(), "postgres://nobody@127.0.0.1:1/none") // never dialled
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	e, _ := fullServer(t, pool)
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}

	routes := map[string]bool{}
	for _, key := range routeKeys(e) {
		routes[key] = true
	}
	// Aliases of /api/v1/wallet/analytics/overview, outside the wallet spec's base path.
	documented := map[string]bool{
		"GET /api/v1/analytics/overview":                         true,
		"GET /api/v1/analytics/overview/:tenantId/:tenantUserId": true,
		"GET /api/v1/analytics/metrics":                          true,
	}
	for _, name := range []string{"auth", "wallet", "payout", "notification", "admin", "ai", "partner", "compliance"} {
		var doc struct {
			BasePath string                                `json:"basePath"`
			Paths    map[string]map[string]json.RawMessage `json:"paths"`
			Tags     []struct{ Name, Description string }  `json:"tags"`
		}
		if err := json.Unmarshal(get("/swagger/"+name+"/doc.json").Body.Bytes(), &doc); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for path, methods := range doc.Paths {
			path = pathParam.ReplaceAllString(path, ":$1")
			for method := range methods {
				method = strings.ToUpper(method)
				key := method + " " + doc.BasePath + path
				documented[key] = true
				// /health and the JWKS live outside the base path
				if !routes[key] && !routes[method+" "+path] {
					t.Errorf("%s documents %s, which the server does not have", name, key)
				}
			}
		}
		for _, tag := range doc.Tags {
			for _, m := range flowImage.FindAllStringSubmatch(tag.Description, -1) {
				if rec := get("/swagger/" + name + "/" + m[1]); rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "image/svg+xml") {
					t.Errorf("%s: tag %s shows %s: %d %s", name, tag.Name, m[1], rec.Code, rec.Header().Get("Content-Type"))
				}
			}
		}
	}
	for key := range routes {
		if strings.Contains(key, " /api/v1/") && !documented[key] {
			t.Errorf("%s is in no Swagger spec", key)
		}
	}
}
