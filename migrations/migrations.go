package migrations

import "embed"

// FS embeds all .up.sql migration files in the migrations directory
//
//go:embed *.up.sql
var FS embed.FS
