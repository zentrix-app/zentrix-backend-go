package config

import "testing"

func TestParseWebhookSources(t *testing.T) {
	secret := "0123456789abcdef0123456789abcdef:with-colon"
	got, err := ParseWebhookSources(" Exness:00000000-0000-0000-0000-00000000e001:" + secret + " ,xm:00000000-0000-0000-0000-00000000e002:" + secret)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || string(got["exness"].Secret) != secret || got["xm"].TenantID.String() != "00000000-0000-0000-0000-00000000e002" {
		t.Fatalf("got %+v", got)
	}
	if empty, err := ParseWebhookSources(""); err != nil || len(empty) != 0 {
		t.Fatal("empty value must give no sources")
	}
	for name, bad := range map[string]string{
		"missing secret": "exness:00000000-0000-0000-0000-00000000e001",
		"bad tenant":     "exness:not-a-uuid:" + secret,
		"short secret":   "exness:00000000-0000-0000-0000-00000000e001:short",
		"duplicate":      "exness:00000000-0000-0000-0000-00000000e001:" + secret + ",EXNESS:00000000-0000-0000-0000-00000000e001:" + secret,
	} {
		if _, err := ParseWebhookSources(bad); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestParseStatementSourcesAndTenants(t *testing.T) {
	got, err := ParseStatementSources("Exness|00000000-0000-0000-0000-00000000e001|https://partner.exness.example/statements|tok:en")
	if err != nil {
		t.Fatal(err)
	}
	if s := got["exness"]; s.URL != "https://partner.exness.example/statements" || s.Token != "tok:en" {
		t.Fatalf("got %+v", s)
	}
	for name, bad := range map[string]string{
		"plain http":           "exness|00000000-0000-0000-0000-00000000e001|http://x.example/s|t",
		"http to a private IP": "exness|00000000-0000-0000-0000-00000000e001|http://10.0.0.5/s|t",
		"missing token":        "exness|00000000-0000-0000-0000-00000000e001|https://x.example/s|",
		"bad tenant":           "exness|nope|https://x.example/s|t",
		"too few parts":        "exness|00000000-0000-0000-0000-00000000e001",
	} {
		if _, err := ParseStatementSources(bad); err == nil {
			t.Errorf("%s accepted", name)
		}
	}

	for _, local := range []string{"http://localhost:9100/statements", "http://127.0.0.1:9100/s", "http://sim.localhost/s"} {
		if _, err := ParseStatementSources("sim|00000000-0000-0000-0000-00000000e001|" + local + "|t"); err != nil {
			t.Errorf("%s rejected: %v", local, err)
		}
	}

	hooks, _ := ParseWebhookSources("exness:00000000-0000-0000-0000-00000000e002:0123456789abcdef0123456789abcdef")
	if _, err := BrokerTenants(hooks, got); err == nil {
		t.Fatal("a broker mapped to two tenants must be refused")
	}
	same, _ := ParseWebhookSources("exness:00000000-0000-0000-0000-00000000e001:0123456789abcdef0123456789abcdef")
	if tenants, err := BrokerTenants(same, got); err != nil || tenants["exness"].String() != "00000000-0000-0000-0000-00000000e001" {
		t.Fatalf("tenants %v, err %v", tenants, err)
	}
}
