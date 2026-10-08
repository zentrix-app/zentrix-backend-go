package migration

import (
	"testing"
	"testing/fstest"
)

func TestParseMigrationName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		filename string
		version  int64
		name     string
		ok       bool
	}{
		{filename: "000001_foundation.up.sql", version: 1, name: "foundation", ok: true},
		{filename: "000042_add_api_clients.up.sql", version: 42, name: "add_api_clients", ok: true},
		{filename: "000000_invalid.up.sql", ok: false},
		{filename: "1_short.up.sql", ok: false},
		{filename: "000002_bad-name.up.sql", ok: false},
		{filename: "000002_down.down.sql", ok: false},
	}

	for _, test := range tests {
		test := test
		t.Run(test.filename, func(t *testing.T) {
			t.Parallel()
			version, name, ok := parseMigrationName(test.filename)
			if version != test.version || name != test.name || ok != test.ok {
				t.Fatalf("parseMigrationName(%q) = (%d, %q, %t), want (%d, %q, %t)",
					test.filename, version, name, ok, test.version, test.name, test.ok)
			}
		})
	}
}

func TestChecksum(t *testing.T) {
	t.Parallel()

	const want = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	if got := checksum([]byte("abc")); got != want {
		t.Fatalf("checksum(abc) = %q, want %q", got, want)
	}
}

func TestLoadMigrationsSortsByVersion(t *testing.T) {
	t.Parallel()

	files := fstest.MapFS{
		"sql/000010_tenth.up.sql":  {Data: []byte("SELECT 10;")},
		"sql/000002_second.up.sql": {Data: []byte("SELECT 2;")},
		"sql/README.md":            {Data: []byte("ignored")},
	}
	got, err := loadMigrations(files)
	if err != nil {
		t.Fatalf("loadMigrations() error = %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("loadMigrations() returned %d migrations, want 2", len(got))
	}
	if got[0].Version != 2 || got[1].Version != 10 {
		t.Fatalf("migration order = [%d, %d], want [2, 10]", got[0].Version, got[1].Version)
	}
}

func TestLoadMigrationsRejectsDuplicateVersion(t *testing.T) {
	t.Parallel()

	files := fstest.MapFS{
		"sql/000001_first.up.sql":  {Data: []byte("SELECT 1;")},
		"sql/000001_second.up.sql": {Data: []byte("SELECT 2;")},
	}
	if _, err := loadMigrations(files); err == nil {
		t.Fatal("loadMigrations() error = nil, want duplicate-version error")
	}
}
