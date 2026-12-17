package store_test

import (
	"fmt"
	"os"
	"testing"

	"sandbox-runner/internal/testutil"
)

const defaultTestDSN = "postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable"

// TestMain gives this package its own scratch database. ClaimJobs and
// ReclaimExpired are global: they pick up any queued or expired job in the
// database regardless of tenant. `go test` runs package binaries in parallel,
// so sharing one database with internal/api lets this package steal jobs that
// API tests submitted. A throwaway database keeps `go test ./...` deterministic
// while still exercising the real migrations and SQL.
func TestMain(m *testing.M) {
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		base = defaultTestDSN
	}
	scratchDSN, drop, err := testutil.ScratchDatabase(base, "sandbox_store_test")
	if err != nil {
		fmt.Fprintf(os.Stderr, "store tests: scratch database unavailable (%v); using the shared test database\n", err)
		drop = func() {}
	} else if err := os.Setenv("TEST_DATABASE_URL", scratchDSN); err != nil {
		fmt.Fprintf(os.Stderr, "store tests: set TEST_DATABASE_URL: %v\n", err)
		drop()
		os.Exit(1)
	}
	code := m.Run()
	drop()
	os.Exit(code)
}
