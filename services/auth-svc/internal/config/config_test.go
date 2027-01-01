package config

import "testing"

func TestValidateProductionSecrets(t *testing.T) {
	valid := func() *Config {
		c := &Config{Environment: "production"}
		c.Database.Password = "s3cret"
		c.Redis.Default.Password = "r3dis"
		c.Auth.DataEncryptionKey = "key"
		return c
	}
	if err := valid().validateProductionSecrets(); err != nil {
		t.Fatalf("valid production config rejected: %v", err)
	}

	cases := map[string]func(c *Config){
		"empty db password":    func(c *Config) { c.Database.Password = "" },
		"default db password":  func(c *Config) { c.Database.Password = DevDBPassword },
		"default redis secret": func(c *Config) { c.Redis.Default.Password = DevRedisPassword },
		"no encryption key":    func(c *Config) { c.Auth.DataEncryptionKey = "" },
	}
	for name, mutate := range cases {
		c := valid()
		mutate(c)
		if err := c.validateProductionSecrets(); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}

	dev := &Config{Environment: "development"}
	dev.Database.Password = DevDBPassword
	if err := dev.validateProductionSecrets(); err != nil {
		t.Fatalf("development must allow dev defaults: %v", err)
	}
}

func TestLoadConfig_NonProductionDefaultsDevPassword(t *testing.T) {
	t.Setenv("CONFIG_PATH", t.TempDir()+"/missing.yaml")
	t.Setenv("AUTH_JWT_PRIVATE_KEY", "dummy")
	t.Setenv("APP_ENV", "staging")
	t.Setenv("DB_PASSWORD", "")
	t.Setenv("REDIS_DB", "1")
	c := LoadConfig()
	if c.Database.Password != DevDBPassword {
		t.Fatalf("non-production should default the dev password, got %q", c.Database.Password)
	}
	if c.Redis.Default.DB != 1 {
		t.Fatalf("REDIS_DB should select the redis database, got %d", c.Redis.Default.DB)
	}
}

func TestEnvironmentPredicates(t *testing.T) {
	for env, want := range map[string]bool{"local": true, "development": true, "Development": true, "staging": false, "production": false} {
		if got := (&Config{Environment: env}).IsLocal(); got != want {
			t.Errorf("IsLocal(%q) = %v, want %v", env, got, want)
		}
	}
	if !(&Config{Environment: "PRODUCTION"}).IsProduction() {
		t.Error("IsProduction must ignore case")
	}
}

func TestParseAdminEmails(t *testing.T) {
	got, err := parseAdminEmails(" B@x.test, a@x.test ,,b@x.test")
	if err != nil || len(got) != 2 || got[0] != "a@x.test" || got[1] != "b@x.test" {
		t.Fatalf("got %v, %v", got, err)
	}
	if got, err := parseAdminEmails(" "); err != nil || len(got) != 0 {
		t.Fatalf("an empty list must keep password sign-in: %v, %v", got, err)
	}
	for _, bad := range []string{",", "a@x.test;b@x.test", "Ann <a@x.test>", "nope"} {
		if _, err := parseAdminEmails(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
