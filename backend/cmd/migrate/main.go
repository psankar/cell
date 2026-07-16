package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil)).With("service", "migrate")
	databaseURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if databaseURL == "" {
		logger.Error("DATABASE_URL is required")
		os.Exit(1)
	}
	cellID := strings.TrimSpace(os.Getenv("CELL_ID"))
	if cellID == "" {
		logger.Error("CELL_ID is required")
		os.Exit(1)
	}
	seedTestData := strings.TrimSpace(os.Getenv("SEED_TEST_DATA"))
	if seedTestData != "true" && seedTestData != "false" {
		logger.Error("SEED_TEST_DATA must be true or false")
		os.Exit(1)
	}
	connection, err := pgx.Connect(context.Background(), databaseURL)
	if err != nil {
		logger.Error("database connection failed", "error", err)
		os.Exit(1)
	}
	defer connection.Close(context.Background())

	if _, err := connection.Exec(context.Background(), `CREATE TABLE IF NOT EXISTS schema_migrations (name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		logger.Error("migration table creation failed", "error", err)
		os.Exit(1)
	}
	files, err := filepath.Glob("/migrations/*.sql")
	if err != nil {
		logger.Error("migration discovery failed", "error", err)
		os.Exit(1)
	}
	sort.Strings(files)
	for _, file := range files {
		if err := applyMigration(context.Background(), connection, file, cellID, seedTestData); err != nil {
			logger.Error("migration failed", "file", file, "error", err)
			os.Exit(1)
		}
		logger.Info("migration checked", "file", filepath.Base(file))
	}
}

func applyMigration(ctx context.Context, connection *pgx.Conn, file, cellID, seedTestData string) error {
	name := filepath.Base(file)
	var applied bool
	if err := connection.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE name = $1)`, name).Scan(&applied); err != nil {
		return err
	}
	if applied {
		return nil
	}
	contents, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	transaction, err := connection.Begin(ctx)
	if err != nil {
		return err
	}
	defer transaction.Rollback(ctx)
	if _, err := transaction.Exec(ctx, `SELECT set_config('app.cell_id', $1, true), set_config('app.seed_test_data', $2, true)`, cellID, seedTestData); err != nil {
		return err
	}
	if _, err := transaction.Exec(ctx, string(contents)); err != nil {
		return fmt.Errorf("execute %s: %w", name, err)
	}
	if _, err := transaction.Exec(ctx, `INSERT INTO schema_migrations (name) VALUES ($1)`, name); err != nil {
		return err
	}
	return transaction.Commit(ctx)
}
