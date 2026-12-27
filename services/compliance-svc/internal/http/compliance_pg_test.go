//go:build pgintegration

// Runs against a database migrated with every file in migrations/:
//
//	COMPLIANCE_PG_TEST_DSN=postgres://... go test -tags pgintegration ./internal/http/
package http

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/middleware"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/security/jwttest"
	"github.com/zentrix-app/zentrix-backend-go/services/compliance-svc/internal/repository"
)

type env struct {
	t    *testing.T
	pool *pgxpool.Pool
	e    *echo.Echo
	keys *jwttest.Pair
}

func newEnv(t *testing.T) *env {
	dsn := os.Getenv("COMPLIANCE_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("COMPLIANCE_PG_TEST_DSN not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	cipher, err := security.NewCipher(bytes.Repeat([]byte{9}, security.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	v := &env{t: t, pool: pool, e: echo.New(), keys: jwttest.NewPair(t)}
	v.e.Use(middleware.Context())
	SetupRoutes(v.e, NewHandler(repository.New(pool, database.NewOutboxRepository(pool), cipher), logger.NewNopLogger()), v.keys.Verifier, pool)
	return v
}

func (v *env) exec(sql string, args ...any) {
	v.t.Helper()
	if _, err := v.pool.Exec(context.Background(), sql, args...); err != nil {
		v.t.Fatalf("%v\n%s", err, sql)
	}
}

func (v *env) scan(dst any, sql string, args ...any) {
	v.t.Helper()
	if err := v.pool.QueryRow(context.Background(), sql, args...).Scan(dst); err != nil {
		v.t.Fatalf("%v\n%s", err, sql)
	}
}

func (v *env) tenant() uuid.UUID {
	id := uuid.New()
	v.exec(`INSERT INTO tenants (id, code, name) VALUES ($1, $2, 'C')`, id, "c-"+id.String())
	return id
}

type member struct {
	id    uuid.UUID
	token string
}

func (v *env) member(tenant uuid.UUID) member {
	v.t.Helper()
	m := member{id: uuid.New()}
	var user int64
	v.scan(&user, `INSERT INTO users (email) VALUES ($1) RETURNING id`, m.id.String()+"@c.local")
	v.exec(`INSERT INTO tenant_users (id, tenant_id, user_id, external_user_uuid, role, tree_path, display_name) VALUES ($1, $2, $3, $4, 'F2', '/', 'Display')`, m.id, tenant, user, m.id.String())
	tok, err := v.keys.Signer.GenerateAccessToken(security.UserTokenClaims{UserID: uint(user), TenantID: tenant, TenantUserID: m.id, Role: "F2"})
	if err != nil {
		v.t.Fatal(err)
	}
	m.token = tok
	return m
}

func (v *env) admin(role string, tenants ...uuid.UUID) string {
	v.t.Helper()
	id := uuid.New()
	v.exec(`INSERT INTO admins (id, email, password_hash, role, name) VALUES ($1, $2, 'x', $3, 'Secret Admin Name')`, id, id.String()+"@c.local", role)
	for _, t := range tenants {
		v.exec(`INSERT INTO admin_tenant_scopes (admin_id, tenant_id) VALUES ($1, $2)`, id, t)
	}
	tok, err := v.keys.Signer.GenerateAdminAccessToken(id.String(), role)
	if err != nil {
		v.t.Fatal(err)
	}
	return tok
}

func (v *env) send(token, method, path, contentType string, body []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/v1"+path, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	v.e.ServeHTTP(rec, req)
	return rec
}

// want sends JSON and returns data; code is the expected error code, or "" for a success.
func want[T any](v *env, status int, code, token, method, path string, body any) T {
	v.t.Helper()
	raw, _ := json.Marshal(body)
	return parse[T](v, status, code, v.send(token, method, path, "application/json", raw), method+" "+path)
}

func parse[T any](v *env, status int, code string, rec *httptest.ResponseRecorder, what string) T {
	v.t.Helper()
	var out struct {
		Code string `json:"code"`
		Data T      `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != status || out.Code != code {
		v.t.Fatalf("%s = %d %q, want %d %q: %s (%v)", what, rec.Code, out.Code, status, code, rec.Body, err)
	}
	return out.Data
}

type obj = map[string]any

const (
	idNumber = "079204001234"
	fullName = "Nguyễn Văn Kín"
)

func photo(t *testing.T, w, h int) []byte {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// form is a valid submission with overrides; a nil value removes the field.
func (v *env) form(override obj) (string, []byte) {
	img := photo(v.t, 64, 40)
	parts := obj{"full_name": fullName, "birth_date": "1990-02-28", "country": "vn", "id_type": "NATIONAL_ID", "id_number": idNumber,
		"id_front": img, "id_back": img, "selfie": photo(v.t, 50, 50)}
	for k, x := range override {
		parts[k] = x
	}
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	for k, x := range parts {
		switch x := x.(type) {
		case string:
			_ = w.WriteField(k, x)
		case []byte:
			// The name and declared type lie on purpose; only the content counts.
			f, _ := w.CreateFormFile(k, k+".txt")
			_, _ = f.Write(x)
		}
	}
	_ = w.Close()
	return w.FormDataContentType(), b.Bytes()
}

func (v *env) submit(m member, override obj) *httptest.ResponseRecorder {
	ct, body := v.form(override)
	return v.send(m.token, "POST", "/kyc", ct, body)
}

// review decides the submission as an admin who has just opened it, passing submitted_at on as the raw text received.
func (v *env) review(status int, code, token string, m member, action, reason string) {
	v.t.Helper()
	path := "/admin/kyc/" + m.id.String()
	seen := want[obj](v, 200, "", token, "GET", path, nil)["submitted_at"]
	want[any](v, status, code, token, "POST", path+"/"+action, obj{"submitted_at": seen, "reason": reason})
}

func (v *env) notices(m member) (n int) {
	v.t.Helper()
	v.scan(&n, `SELECT COUNT(*) FROM outbox_messages WHERE service = $1 AND key = $2`, repository.NotificationOutboxService, m.id.String())
	return n
}

func TestPG_KYCStateMachine(t *testing.T) {
	v := newEnv(t)
	tenant := v.tenant()
	m, op := v.member(tenant), v.admin("OPERATOR", tenant)
	status := func(wantStatus string) repository.KYCStatus {
		t.Helper()
		s := want[repository.KYCStatus](v, 200, "", m.token, "GET", "/kyc", nil)
		if s.Status != wantStatus {
			t.Fatalf("status = %+v, want %s", s, wantStatus)
		}
		return s
	}
	admin := "/admin/kyc/" + m.id.String()

	status("NONE")
	want[any](v, 404, "not_found", op, "POST", admin+"/approve", obj{"submitted_at": time.Now()})
	parse[any](v, 201, "", v.submit(m, nil), "submit")
	status("PENDING")
	parse[any](v, 409, "kyc_state_changed", v.submit(m, nil), "submit again")

	first := want[obj](v, 200, "", op, "GET", admin, nil)["submitted_at"]
	want[any](v, 422, "invalid_submitted_at", op, "POST", admin+"/approve", obj{})
	want[any](v, 422, "invalid_submitted_at", op, "POST", admin+"/reject", obj{"reason": "x"})
	v.review(422, "invalid_reason", op, m, "reject", " ")
	v.review(200, "", op, m, "reject", "Ảnh mờ, số "+idNumber)
	if s := status("REJECTED"); !strings.Contains(s.RejectReason, "Ảnh mờ") {
		t.Errorf("reason = %q", s.RejectReason)
	}
	v.review(409, "kyc_state_changed", op, m, "approve", "")

	// A passport has no back side, so the old one must not survive the new submission.
	parse[any](v, 201, "", v.submit(m, obj{"id_type": "PASSPORT", "id_back": nil}), "submit a passport")
	if s := status("PENDING"); s.RejectReason != "" {
		t.Errorf("old reason kept: %+v", s)
	}
	if d := want[repository.KYCDetail](v, 200, "", op, "GET", admin, nil); strings.Join(d.Documents, ",") != "ID_FRONT,SELFIE" {
		t.Errorf("documents = %v", d.Documents)
	}
	// An admin still looking at the first submission must not decide the second one.
	for _, action := range []string{"approve", "reject"} {
		want[any](v, 409, "kyc_state_changed", op, "POST", admin+"/"+action, obj{"submitted_at": first, "reason": "old page"})
	}
	status("PENDING")
	v.review(200, "", op, m, "approve", "")
	status("APPROVED")
	parse[any](v, 409, "kyc_state_changed", v.submit(m, nil), "submit after approval")
	v.review(409, "kyc_state_changed", op, m, "reject", "late")
	if n := v.notices(m); n != 2 {
		t.Errorf("%d notices for two decisions", n)
	}

	v.exec(`INSERT INTO feature_flag_overrides (flag_key, tenant_id, enabled) VALUES ('kyc_required', $1, TRUE)`, tenant)
	if s := status("APPROVED"); s.Required {
		t.Error("a globally disabled flag must win over the tenant's override")
	}
}

func TestPG_KYCOnlyOneOfManySubmissionsWins(t *testing.T) {
	v := newEnv(t)
	m := v.member(v.tenant())
	ct, body := v.form(nil)
	codes := make([]int, 6)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Go(func() { codes[i] = v.send(m.token, "POST", "/kyc", ct, body).Code })
	}
	wg.Wait()
	won := 0
	for _, c := range codes {
		if c == 201 {
			won++
		} else if c != 409 {
			t.Errorf("code %d", c)
		}
	}
	if won != 1 {
		t.Errorf("%d submissions were stored: %v", won, codes)
	}
}

func TestPG_KYCDataIsSealedAndStaysOutOfLogs(t *testing.T) {
	v := newEnv(t)
	tenant := v.tenant()
	m, victim, op := v.member(tenant), v.member(tenant), v.admin("OPERATOR", tenant)
	admin := "/admin/kyc/" + m.id.String()
	parse[any](v, 201, "", v.submit(m, nil), "submit")
	parse[any](v, 201, "", v.submit(victim, obj{"id_number": "OTHER-1"}), "submit")

	d := want[repository.KYCDetail](v, 200, "", op, "GET", admin, nil)
	if d.FullName != fullName || d.IDNumber != idNumber || d.BirthDate != "1990-02-28" || d.Country != "VN" || len(d.Documents) != 3 {
		t.Errorf("detail = %+v", d)
	}
	if list := v.send(op, "GET", "/admin/kyc", "", nil).Body.String(); !strings.Contains(list, m.id.String()) || strings.Contains(list, idNumber) || strings.Contains(list, fullName) {
		t.Errorf("list = %s", list)
	}
	img := v.send(op, "GET", admin+"/documents/SELFIE", "", nil)
	if img.Code != 200 || !bytes.Equal(img.Body.Bytes(), photo(t, 50, 50)) || img.Header().Get("Cache-Control") != "no-store" ||
		img.Header().Get("Content-Type") != "image/png" || img.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("document = %d %v", img.Code, img.Header())
	}
	v.review(200, "", op, m, "reject", "Số "+idNumber+" sai")

	var stored string
	v.scan(&stored, `SELECT row_to_json(k)::text || (SELECT string_agg(row_to_json(d)::text, '') FROM kyc_documents d WHERE d.tenant_user_id = k.tenant_user_id)
		FROM (SELECT full_name_enc, birth_date_enc, id_number_enc, tenant_user_id FROM kyc_profiles) k WHERE k.tenant_user_id = $1`, m.id)
	var logged string
	v.scan(&logged, `SELECT string_agg(row_to_json(l)::text, '') || (SELECT string_agg(convert_from(o.payload, 'UTF8'), '') FROM outbox_messages o WHERE o.key = $1)
		FROM admin_audit_logs l WHERE l.target_id = $1`, m.id.String())
	for _, secret := range []string{idNumber, "Kín", "1990-02-28", "iVBORw0KGgo"} {
		if strings.Contains(stored, secret) || strings.Contains(logged, secret) {
			t.Errorf("%q is readable in the database", secret)
		}
	}
	for _, action := range []string{"kyc.view", "kyc.document.view", "kyc.reject"} {
		if !strings.Contains(logged, `"`+action+`"`) {
			t.Errorf("%s is not audited", action)
		}
	}

	// A ciphertext moved to another member or another field must not open.
	v.exec(`UPDATE kyc_profiles SET id_number_enc = (SELECT id_number_enc FROM kyc_profiles WHERE tenant_user_id = $1) WHERE tenant_user_id = $2`, m.id, victim.id)
	if r := v.send(op, "GET", "/admin/kyc/"+victim.id.String(), "", nil); r.Code != 500 || strings.Contains(r.Body.String(), idNumber) {
		t.Errorf("swapped member = %d %s", r.Code, r.Body)
	}
	v.exec(`UPDATE kyc_profiles SET full_name_enc = id_number_enc WHERE tenant_user_id = $1`, m.id)
	if r := v.send(op, "GET", admin, "", nil); r.Code != 500 {
		t.Errorf("swapped field = %d", r.Code)
	}
}

func TestPG_KYCScope(t *testing.T) {
	v := newEnv(t)
	tenant, other := v.tenant(), v.tenant()
	m := v.member(tenant)
	parse[any](v, 201, "", v.submit(m, nil), "submit")
	foreign, broker := v.admin("OPERATOR", other), v.admin("TENANT", tenant)
	admin := "/admin/kyc/" + m.id.String()
	for _, r := range [][2]string{{"GET", admin}, {"GET", admin + "/documents/ID_FRONT"}, {"POST", admin + "/approve"}, {"POST", admin + "/reject"}} {
		for who, token := range map[string]string{"another tenant's operator": foreign, "the broker": broker, "the member": m.token} {
			if got := v.send(token, r[0], r[1], "application/json", []byte(`{"reason":"x"}`)); got.Code != 403 {
				t.Errorf("%s %s as %s = %d", r[0], r[1], who, got.Code)
			}
		}
	}
	if list := want[[]repository.KYCRow](v, 200, "", foreign, "GET", "/admin/kyc", nil); len(list) != 0 {
		t.Errorf("foreign list = %+v", list)
	}
	want[any](v, 403, "tenant_out_of_scope", foreign, "GET", "/admin/kyc?tenant_id="+tenant.String(), nil)
	want[any](v, 404, "not_found", v.admin("OPERATOR", tenant), "GET", admin+"/documents/PASSWD", nil)
	if s := want[repository.KYCStatus](v, 200, "", m.token, "GET", "/kyc", nil); s.Status != "PENDING" {
		t.Errorf("a refused call changed the profile: %+v", s)
	}
}

func TestPG_KYCRefusesBadForms(t *testing.T) {
	v := newEnv(t)
	m := v.member(v.tenant())
	small := photo(t, 64, 40)
	wide := photo(t, maxImageSide+1, 20)
	for name, tc := range map[string]struct {
		override obj
		status   int
		code     string
	}{
		"script as image":  {obj{"selfie": []byte("<svg onload=alert(1)>")}, 422, "invalid_image"},
		"gif":              {obj{"selfie": []byte("GIF89a\x40\x00\x40\x00\x00\x00\x00;")}, 422, "invalid_image"},
		"too wide":         {obj{"selfie": wide}, 422, "invalid_image_size"},
		"over 5 MB":        {obj{"id_front": append(small[:len(small):len(small)], make([]byte, maxImageBytes)...)}, 413, "file_too_large"},
		"no back side":     {obj{"id_back": nil}, 422, "missing_id_back"},
		"no selfie":        {obj{"selfie": nil}, 422, "missing_selfie"},
		"minor":            {obj{"birth_date": time.Now().UTC().AddDate(-18, 0, 1).Format(time.DateOnly)}, 422, "under_age"},
		"impossible date":  {obj{"birth_date": "1990-02-30"}, 422, "invalid_birth_date"},
		"unknown country":  {obj{"country": "ZZ"}, 422, "invalid_country"},
		"bad id type":      {obj{"id_type": "LIBRARY"}, 422, "invalid_id_type"},
		"bad id number":    {obj{"id_number": "<b>1</b>"}, 422, "invalid_id_number"},
		"unexpected field": {obj{"status": "APPROVED"}, 400, "bad_request"},
	} {
		t.Run(name, func(t *testing.T) {
			v := *v
			v.t = t
			parse[any](&v, tc.status, tc.code, v.submit(m, tc.override), "submit")
		})
	}
	want[any](v, 400, "bad_request", m.token, "POST", "/kyc", obj{"full_name": "x"})
	birthday := time.Now().UTC().AddDate(-18, 0, 0)
	if birthday.Day() == time.Now().UTC().Day() {
		parse[any](v, 201, "", v.submit(m, obj{"birth_date": birthday.Format(time.DateOnly)}), "18 today")
	}
}

// The list in the handler and the CHECK in the database have to agree.
func TestPG_TicketCategories(t *testing.T) {
	v := newEnv(t)
	m := v.member(v.tenant())
	for _, category := range categories {
		body := obj{"category": category, "subject": "s", "body": "b"}
		if tk := want[repository.Ticket](v, 201, "", m.token, "POST", "/support/tickets", body); tk.Category != category {
			t.Errorf("category = %q, want %q", tk.Category, category)
		}
	}
	want[any](v, 422, "invalid_category", m.token, "POST", "/support/tickets", obj{"category": "BUG", "subject": "s", "body": "b"})
}

// Feedback nobody answered must not stop a member from asking for help, nor the other way round.
func TestPG_FeedbackHasItsOwnLimit(t *testing.T) {
	v := newEnv(t)
	m := v.member(v.tenant())
	help, _ := json.Marshal(obj{"category": "WITHDRAWAL", "subject": "s", "body": "b"})
	feedback, _ := json.Marshal(obj{"category": "FEEDBACK", "subject": "s", "body": "b"})
	// Sent together, so the limit also has to hold for requests that race.
	send := func(n int, body []byte) map[int]int {
		codes := make([]int, n)
		var wg sync.WaitGroup
		for i := range codes {
			wg.Go(func() { codes[i] = v.send(m.token, "POST", "/support/tickets", "application/json", body).Code })
		}
		wg.Wait()
		tally := map[int]int{}
		for _, c := range codes {
			tally[c]++
		}
		return tally
	}

	if got := send(24, feedback); got[201] != 20 || got[429] != 4 {
		t.Errorf("feedback = %v, want 20 created and 4 refused", got)
	}
	if got := send(6, help); got[201] != 5 || got[409] != 1 {
		t.Errorf("help after feedback = %v, want 5 created and 1 refused", got)
	}
	want[any](v, 429, "too_much_feedback", m.token, "POST", "/support/tickets", json.RawMessage(feedback))

	v.exec(`UPDATE support_tickets SET created_at = NOW() - INTERVAL '25 hours' WHERE tenant_user_id = $1 AND category = 'FEEDBACK'`, m.id)
	want[any](v, 201, "", m.token, "POST", "/support/tickets", json.RawMessage(feedback))
	want[any](v, 409, "too_many_open_tickets", m.token, "POST", "/support/tickets", json.RawMessage(help))
}

func TestPG_AdminTicketQueue(t *testing.T) {
	v := newEnv(t)
	tenant := v.tenant()
	m, op, foreign := v.member(tenant), v.admin("OPERATOR", tenant), v.admin("OPERATOR", v.tenant())
	for _, tk := range []struct {
		subject, category, status string
		hoursAgo                  int
	}{
		{"feedback", "FEEDBACK", "OPEN", 9},
		{"account", "ACCOUNT", "OPEN", 8},
		{"commission", "COMMISSION", "OPEN", 3},
		{"withdrawal", "WITHDRAWAL", "OPEN", 2},
		{"answered withdrawal", "WITHDRAWAL", "ANSWERED", 7},
		{"answered feedback", "FEEDBACK", "ANSWERED", 1},
	} {
		v.exec(`INSERT INTO support_tickets (tenant_id, tenant_user_id, category, subject, status, updated_at) VALUES ($1, $2, $3, $4, $5, NOW() - $6 * INTERVAL '1 hour')`,
			tenant, m.id, tk.category, tk.subject, tk.status, tk.hoursAgo)
	}
	subjects := func(token, query string) string {
		t.Helper()
		var out []string
		for _, tk := range want[[]repository.Ticket](v, 200, "", token, "GET", "/admin/support/tickets"+query, nil) {
			out = append(out, tk.Subject)
		}
		return strings.Join(out, ", ")
	}

	for _, tc := range []struct{ token, query, want string }{
		{op, "", "commission, withdrawal, feedback, account, answered feedback, answered withdrawal"},
		{op, "?status=OPEN&page_size=1&page=2", "withdrawal"},
		{op, "?status=ANSWERED", "answered feedback, answered withdrawal"},
		{op, "?category=feedback", "feedback, answered feedback"},
		{op, "?category=WITHDRAWAL&status=OPEN", "withdrawal"},
		{op, "?category=OTHER", ""},
		{foreign, "?category=WITHDRAWAL", ""},
	} {
		if got := subjects(tc.token, tc.query); got != tc.want {
			t.Errorf("%q = %q, want %q", tc.query, got, tc.want)
		}
	}
	want[any](v, 400, "bad_request", op, "GET", "/admin/support/tickets?category=BUG", nil)
}

func TestPG_TicketOwnershipAndFlow(t *testing.T) {
	v := newEnv(t)
	tenant, other := v.tenant(), v.tenant()
	m, peer := v.member(tenant), v.member(tenant)
	op, foreign := v.admin("OPERATOR", tenant), v.admin("OPERATOR", other)

	open := obj{"category": "WITHDRAWAL", "subject": "Chưa nhận tiền", "body": "Lệnh rút của tôi đâu?", "reference": "W1"}
	tk := want[repository.Ticket](v, 201, "", m.token, "POST", "/support/tickets", open)
	mine, admin := "/support/tickets/"+tk.ID.String(), "/admin/support/tickets/"+tk.ID.String()
	if tk.Status != "OPEN" || len(tk.Messages) != 1 || tk.Messages[0].From != "MEMBER" {
		t.Fatalf("ticket = %+v", tk)
	}

	for path, body := range map[string]any{"": nil, "/messages": obj{"body": "hi"}, "/close": nil} {
		method := http.MethodPost
		if path == "" {
			method = http.MethodGet
		}
		want[any](v, 404, "not_found", peer.token, method, mine+path, body)
		want[any](v, 404, "not_found", foreign, method, admin+path, body)
	}
	if list := want[[]repository.Ticket](v, 200, "", peer.token, "GET", "/support/tickets", nil); len(list) != 0 {
		t.Errorf("peer sees %+v", list)
	}
	if list := want[[]repository.Ticket](v, 200, "", foreign, "GET", "/admin/support/tickets", nil); len(list) != 0 {
		t.Errorf("foreign operator sees %+v", list)
	}

	if got := want[repository.Ticket](v, 201, "", op, "POST", admin+"/messages", obj{"body": "Đang xử lý"}); got.Status != "ANSWERED" || got.Messages[1].AuthorName != "Secret Admin Name" {
		t.Errorf("answered = %+v", got)
	}
	if n := v.notices(m); n != 1 {
		t.Errorf("%d notices", n)
	}
	raw := v.send(m.token, "GET", mine, "", nil).Body.String()
	if strings.Contains(raw, "Secret Admin Name") || !strings.Contains(raw, `"author_name":"Zentrix"`) {
		t.Errorf("the member sees who answered: %s", raw)
	}
	if got := want[repository.Ticket](v, 201, "", m.token, "POST", mine+"/messages", obj{"body": "Cảm ơn"}); got.Status != "OPEN" || len(got.Messages) != 3 {
		t.Errorf("reopened = %+v", got)
	}
	want[any](v, 200, "", m.token, "POST", mine+"/close", nil)
	want[any](v, 409, "ticket_closed", m.token, "POST", mine+"/messages", obj{"body": "nữa"})
	want[any](v, 409, "ticket_closed", op, "POST", admin+"/messages", obj{"body": "nữa"})
	want[any](v, 409, "ticket_closed", op, "POST", admin+"/close", nil)

	// Requests sent together must not slip past the limit.
	codes := make([]int, 12)
	body, _ := json.Marshal(open)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Go(func() { codes[i] = v.send(m.token, "POST", "/support/tickets", "application/json", body).Code })
	}
	wg.Wait()
	created := 0
	for _, c := range codes {
		if c == 201 {
			created++
		} else if c != 409 {
			t.Errorf("code %d", c)
		}
	}
	if created != 5 {
		t.Errorf("%d open tickets, want 5", created)
	}
}
