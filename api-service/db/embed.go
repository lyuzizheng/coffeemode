package db

import "embed"

// MigrationsFS embeds all SQL migration files into the binary so the server
// can run migrations from any working directory (including container images).
//
//go:embed migrations/*.sql
var MigrationsFS embed.FS
