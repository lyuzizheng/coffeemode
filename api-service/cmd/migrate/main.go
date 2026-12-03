// Command migrate applies embedded CoffeeMode SQL migrations against DATABASE_URL
// using the canonical golang-migrate schema_migrations ledger.
package main

import (
	"context"
	"flag"
	"os"
	"strings"

	"coffeemode-api/common/logger"
	"coffeemode-api/dal"
)

func main() {
	dbFlag := flag.String("database", "", "Postgres connection string (defaults to MIGRATOR_DATABASE_URL, then DATABASE_URL)")
	flag.Parse()

	zapLogger := logger.NewLogger(false)
	defer zapLogger.Stop()

	dbURL := strings.TrimSpace(*dbFlag)
	if dbURL == "" {
		dbURL = strings.TrimSpace(os.Getenv("MIGRATOR_DATABASE_URL"))
	}
	if dbURL == "" {
		dbURL = strings.TrimSpace(os.Getenv("DATABASE_URL"))
	}
	if dbURL == "" {
		logger.CtxFatalf(context.Background(), "[cmd/migrate] MIGRATOR_DATABASE_URL, DATABASE_URL, or -database is required")
	}

	dal.RunMigrations(dbURL)
}
