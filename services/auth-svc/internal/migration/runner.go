package migration

import (
	"context"
	"database/sql"
	"embed"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
)

const advisoryLockKey int64 = 0x617574685F737663 // "auth_svc"

//go:embed sql/*.up.sql
var migrationFiles embed.FS

// Run applies all pending embedded migrations in version order via core database migration engine
func Run(ctx context.Context, db *sql.DB) error {
	return database.RunMigrationsFS(ctx, db, migrationFiles, "sql", advisoryLockKey)
}
