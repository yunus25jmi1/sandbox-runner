// Package testutil provides test-only fixtures backed by a real Postgres.
package testutil

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"sandbox-runner/db"
	"sandbox-runner/internal/store"
)

// defaultDSN matches docker-compose.yml so `go test ./...` works directly after
// `docker compose up -d postgres`. TEST_DATABASE_URL overrides it.
const defaultDSN = "postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable"

var (
	migrateOnce sync.Once
	migrateErr  error

	adminOnce sync.Once
	adminPool *pgxpool.Pool
	adminErr  error
)

// NewDB returns a Store against the test database, applying migrations once per
// process. It skips the test when the database is unreachable.
func NewDB(t testing.TB) *store.Store {
	t.Helper()
	dsn := dsn()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	probe, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Skipf("test database unavailable (%v); start it with `docker compose up -d postgres`", err)
	}
	_ = probe.Close(ctx)

	migrateOnce.Do(func() { migrateErr = migrate(dsn) })
	if migrateErr != nil {
		t.Fatalf("migrate test database: %v", migrateErr)
	}

	st, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if err := st.Ping(ctx); err != nil {
		st.Close()
		t.Fatalf("ping store: %v", err)
	}
	t.Cleanup(st.Close)
	return st
}

// SeedTenant inserts a fresh tenant and removes it after the test so repeated
// runs never collide on idempotency keys.
func SeedTenant(t testing.TB) string {
	t.Helper()
	pool := admin(t)
	var id string
	err := pool.QueryRow(context.Background(), `
		insert into tenants (name) values ('test-' || gen_random_uuid()::text)
		returning id::text`).Scan(&id)
	if err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(),
			`delete from tenants where id = $1::uuid`, id); err != nil {
			t.Errorf("cleanup tenant %s: %v", id, err)
		}
	})
	return id
}

// SeedAPIKey registers rawKey as an active key for tenantID.
func SeedAPIKey(t *testing.T, tenantID, rawKey string) {
	t.Helper()
	sum := sha256.Sum256([]byte(rawKey))
	if _, err := admin(t).Exec(context.Background(), `
		insert into api_keys (key_hash, tenant_id, label)
		values ($1, $2::uuid, 'test')`, sum[:], tenantID); err != nil {
		t.Fatalf("seed api key: %v", err)
	}
}

// RevokeAPIKey revokes rawKey, as a tenant admin would.
func RevokeAPIKey(t *testing.T, rawKey string) {
	t.Helper()
	sum := sha256.Sum256([]byte(rawKey))
	tag, err := admin(t).Exec(context.Background(),
		`update api_keys set revoked_at = now() where key_hash = $1`, sum[:])
	if err != nil {
		t.Fatalf("revoke api key: %v", err)
	}
	if tag.RowsAffected() != 1 {
		t.Fatalf("revoke api key: %d rows affected, want 1", tag.RowsAffected())
	}
}

// SeedJobs inserts n queued jobs for a fresh tenant and returns their IDs. The
// tenant is removed when the test ends.
func SeedJobs(t testing.TB, n int) []string {
	t.Helper()
	tenantID := SeedTenant(t)
	rows, err := admin(t).Query(context.Background(), `
		insert into jobs (tenant_id, idempotency_key, payload_hash, image_ref, argv, env, stdin)
		select $1::uuid,
		       'seed-' || g,
		       sha256(convert_to('{"seed":' || g || '}', 'UTF8')),
		       'alpine@sha256:' || repeat('a', 64),
		       array['sh', '-c', 'true'],
		       jsonb_build_object('KEY', 'value-' || g),
		       case when g % 2 = 0 then 'stdin-' || g end
		from generate_series(1, $2) g
		returning id::text`, tenantID, n)
	if err != nil {
		t.Fatalf("seed jobs: %v", err)
	}
	defer rows.Close()

	ids := make([]string, 0, n)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("seed jobs: scan: %v", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("seed jobs: %v", err)
	}
	if len(ids) != n {
		t.Fatalf("seed jobs: inserted %d, want %d", len(ids), n)
	}
	return ids
}

// ExecAdmin runs one statement on the test database admin pool so constraint
// tests can probe the schema directly.
func ExecAdmin(t *testing.T, sql string, args ...any) (int64, error) {
	t.Helper()
	tag, err := admin(t).Exec(context.Background(), sql, args...)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// SetLogFields writes log metadata onto any job row, letting tests exercise
// requeue cleanup without calling CompleteJob first.
func SetLogFields(t *testing.T, jobID, key string, bytes int64, truncated bool) {
	t.Helper()
	tag, err := admin(t).Exec(context.Background(), `
		update jobs
		set log_object_key = $2, log_bytes = $3, log_truncated = $4
		where id = $1::uuid`, jobID, key, bytes, truncated)
	if err != nil {
		t.Fatalf("set log fields for job %s: %v", jobID, err)
	}
	if tag.RowsAffected() != 1 {
		t.Fatalf("set log fields for job %s: %d rows affected, want 1", jobID, tag.RowsAffected())
	}
}

// JobNextRunDelay returns next_run_at - now() measured inside the database so
// backoff-window assertions do not depend on clock skew between Go and
// Postgres.
func JobNextRunDelay(t *testing.T, jobID string) time.Duration {
	t.Helper()
	var seconds float64
	err := admin(t).QueryRow(context.Background(), `
		select extract(epoch from (next_run_at - now()))
		from jobs where id = $1::uuid`, jobID).Scan(&seconds)
	if err != nil {
		t.Fatalf("read next_run_at for job %s: %v", jobID, err)
	}
	return time.Duration(seconds * float64(time.Second))
}

// ClearBackoff moves a job's next_run_at into the past so a test can claim a
// requeued job without waiting out its backoff.
func ClearBackoff(t *testing.T, jobID string) {
	t.Helper()
	tag, err := admin(t).Exec(context.Background(), `
		update jobs set next_run_at = now() - interval '1 second'
		where id = $1::uuid`, jobID)
	if err != nil {
		t.Fatalf("clear backoff for job %s: %v", jobID, err)
	}
	if tag.RowsAffected() != 1 {
		t.Fatalf("clear backoff for job %s: %d rows affected, want 1", jobID, tag.RowsAffected())
	}
}

// QueryInt64 evaluates one scalar SQL expression on the test database so tests
// can probe schema expressions directly.
func QueryInt64(t *testing.T, sql string) int64 {
	t.Helper()
	var value int64
	if err := admin(t).QueryRow(context.Background(), sql).Scan(&value); err != nil {
		t.Fatalf("query %q: %v", sql, err)
	}
	return value
}

// ForceExpire moves a leased job's lease into the past for reclaim tests.
func ForceExpire(t *testing.T, jobID string) {
	t.Helper()
	tag, err := admin(t).Exec(context.Background(), `
		update jobs set lease_expires_at = now() - interval '1 second'
		where id = $1::uuid`, jobID)
	if err != nil {
		t.Fatalf("force expire job: %v", err)
	}
	if tag.RowsAffected() != 1 {
		t.Fatalf("force expire job %s: %d rows affected, want 1", jobID, tag.RowsAffected())
	}
}

func dsn() string {
	if value := os.Getenv("TEST_DATABASE_URL"); value != "" {
		return value
	}
	return defaultDSN
}

// ScratchDatabase creates an empty database alongside base and returns its DSN
// plus a cleanup function that force-drops it. Connecting through the server's
// maintenance database is required because a database cannot be created from
// inside itself. The name includes prefix, PID, and a timestamp so parallel
// package test binaries get disjoint queues.
func ScratchDatabase(base, prefix string) (string, func(), error) {
	parsed, err := url.Parse(base)
	if err != nil {
		return "", nil, fmt.Errorf("parse test database URL: %w", err)
	}
	if parsed.Scheme == "" || parsed.Path == "" || parsed.Path == "/" {
		return "", nil, fmt.Errorf("test database URL %q is not a postgres URL", base)
	}
	name := fmt.Sprintf("%s_%d_%d", prefix, os.Getpid(), time.Now().UnixNano())
	quoted := pgx.Identifier{name}.Sanitize()

	adminURL := *parsed
	adminURL.Path = "/postgres"
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, adminURL.String())
	if err != nil {
		return "", nil, fmt.Errorf("connect maintenance database: %w", err)
	}
	if _, err := conn.Exec(ctx, "create database "+quoted); err != nil {
		_ = conn.Close(ctx)
		return "", nil, fmt.Errorf("create scratch database: %w", err)
	}
	if err := conn.Close(ctx); err != nil {
		return "", nil, fmt.Errorf("close maintenance connection: %w", err)
	}

	scratch := *parsed
	scratch.Path = "/" + name
	drop := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		conn, err := pgx.Connect(ctx, adminURL.String())
		if err != nil {
			fmt.Fprintf(os.Stderr, "testutil: drop scratch database %s: %v\n", name, err)
			return
		}
		defer conn.Close(context.WithoutCancel(ctx))
		// force also terminates any pool that outlived the tests.
		if _, err := conn.Exec(ctx, "drop database if exists "+quoted+" with (force)"); err != nil {
			fmt.Fprintf(os.Stderr, "testutil: drop scratch database %s: %v\n", name, err)
		}
	}
	return scratch.String(), drop, nil
}

func migrate(dsn string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer conn.Close(context.WithoutCancel(ctx))
	_, err = store.Migrate(ctx, conn, db.Migrations)
	return err
}

func admin(t testing.TB) *pgxpool.Pool {
	t.Helper()
	adminOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		adminPool, adminErr = pgxpool.New(ctx, dsn())
		if adminErr == nil {
			adminErr = adminPool.Ping(ctx)
		}
	})
	if adminErr != nil {
		t.Fatalf("open admin pool: %v", adminErr)
	}
	return adminPool
}
