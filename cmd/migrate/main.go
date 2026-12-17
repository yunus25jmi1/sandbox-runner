// Command migrate applies the embedded schema migrations.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/jackc/pgx/v5"

	"sandbox-runner/db"
	"sandbox-runner/internal/config"
	"sandbox-runner/internal/store"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	slog.SetDefault(logger)
	if err := run(); err != nil {
		logger.Error("migration failed", "error", err)
		os.Exit(1)
	}
}

func run() error {
	dsn, err := config.DatabaseURL()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return fmt.Errorf("connect database: %w", err)
	}
	defer conn.Close(context.Background())

	applied, err := store.Migrate(ctx, conn, db.Migrations)
	if err != nil {
		return err
	}
	if len(applied) == 0 {
		slog.Info("no migrations applied")
		return nil
	}
	slog.Info("migrations applied", "versions", applied)
	return nil
}
