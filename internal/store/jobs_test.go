package store_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"sandbox-runner/internal/store"
	"sandbox-runner/internal/testutil"
)

func TestSubmitJob(t *testing.T) {
	st := testutil.NewDB(t)
	ctx := context.Background()
	tenantID := testutil.SeedTenant(t)
	params := newParams(tenantID, "submit-key")

	job, created, err := st.SubmitJob(ctx, params)
	if err != nil {
		t.Fatalf("SubmitJob() error = %v", err)
	}
	if !created {
		t.Fatal("SubmitJob() created = false, want true for a new key")
	}
	if job.ID == "" {
		t.Fatal("SubmitJob() returned an empty job id")
	}
	if job.TenantID != tenantID {
		t.Fatalf("SubmitJob() tenant = %q, want %q", job.TenantID, tenantID)
	}
	if job.Status != "queued" {
		t.Fatalf("SubmitJob() status = %q, want queued", job.Status)
	}
	if job.Attempts != 0 {
		t.Fatalf("SubmitJob() attempts = %d, want 0", job.Attempts)
	}
	if !slices.Equal(job.Argv, params.Argv) {
		t.Fatalf("SubmitJob() argv = %v, want %v", job.Argv, params.Argv)
	}
	if !slices.Equal(job.EnvKeys, []string{"A", "B"}) {
		t.Fatalf("SubmitJob() env keys = %v, want [A B]", job.EnvKeys)
	}
	if job.HasStdin {
		t.Fatal("SubmitJob() has_stdin = true, want false")
	}

	replay, created, err := st.SubmitJob(ctx, params)
	if err != nil {
		t.Fatalf("SubmitJob() replay error = %v", err)
	}
	if created {
		t.Fatal("SubmitJob() replay created = true, want false")
	}
	if replay.ID != job.ID {
		t.Fatalf("SubmitJob() replay id = %q, want %q", replay.ID, job.ID)
	}
	if !slices.Equal(replay.EnvKeys, job.EnvKeys) {
		t.Fatalf("SubmitJob() replay env keys = %v, want %v", replay.EnvKeys, job.EnvKeys)
	}

	conflicting := params
	conflicting.PayloadHash = sha256.Sum256([]byte("different payload"))
	if _, _, err := st.SubmitJob(ctx, conflicting); !errors.Is(err, store.ErrIdempotencyConflict) {
		t.Fatalf("SubmitJob() conflicting hash error = %v, want ErrIdempotencyConflict", err)
	}

	withStdin := newParams(tenantID, "submit-stdin")
	withStdin.Stdin = []byte("hello")
	stdinJob, created, err := st.SubmitJob(ctx, withStdin)
	if err != nil {
		t.Fatalf("SubmitJob() with stdin error = %v", err)
	}
	if !created || !stdinJob.HasStdin {
		t.Fatalf("SubmitJob() with stdin created = %v, has_stdin = %v, want true/true",
			created, stdinJob.HasStdin)
	}
}

func TestGetJob(t *testing.T) {
	st := testutil.NewDB(t)
	ctx := context.Background()
	tenantID := testutil.SeedTenant(t)
	otherTenantID := testutil.SeedTenant(t)
	params := newParams(tenantID, "get-key")

	submitted, _, err := st.SubmitJob(ctx, params)
	if err != nil {
		t.Fatalf("SubmitJob() error = %v", err)
	}

	job, err := st.GetJob(ctx, tenantID, submitted.ID)
	if err != nil {
		t.Fatalf("GetJob() error = %v", err)
	}
	if job.ID != submitted.ID || job.TenantID != tenantID {
		t.Fatalf("GetJob() = (%q, %q), want (%q, %q)",
			job.ID, job.TenantID, submitted.ID, tenantID)
	}
	if !slices.Equal(job.EnvKeys, []string{"A", "B"}) {
		t.Fatalf("GetJob() env keys = %v, want [A B]", job.EnvKeys)
	}

	tests := []struct {
		name     string
		tenantID string
		jobID    string
	}{
		{name: "foreign tenant", tenantID: otherTenantID, jobID: submitted.ID},
		{name: "malformed job id", tenantID: tenantID, jobID: "not-a-uuid"},
		{name: "malformed tenant id", tenantID: "not-a-uuid", jobID: submitted.ID},
		{name: "well-formed missing job", tenantID: tenantID, jobID: "00000000-0000-0000-0000-000000000000"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := st.GetJob(ctx, tt.tenantID, tt.jobID); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("GetJob() error = %v, want ErrNotFound", err)
			}
		})
	}
}

// TestGetJobByID covers the worker's unscoped lookup, including the UUID guard
// that keeps malformed container labels away from a uuid cast (22P02).
func TestGetJobByID(t *testing.T) {
	st := testutil.NewDB(t)
	ctx := context.Background()
	tenantID := testutil.SeedTenant(t)

	params := newParams(tenantID, "get-by-id-key")
	params.Env = map[string]string{"A": "1"}
	params.Stdin = []byte("stdin payload")
	submitted, created, err := st.SubmitJob(ctx, params)
	if err != nil {
		t.Fatalf("SubmitJob() error = %v", err)
	}
	if !created {
		t.Fatal("SubmitJob() created = false, want true")
	}

	got, err := st.GetJobByID(ctx, submitted.ID)
	if err != nil {
		t.Fatalf("GetJobByID() error = %v", err)
	}
	if got.ID != submitted.ID || got.TenantID != tenantID || got.Status != "queued" {
		t.Fatalf("GetJobByID() = (%q, %q, %q), want (%q, %q, queued)",
			got.ID, got.TenantID, got.Status, submitted.ID, tenantID)
	}
	if !slices.Equal(got.EnvKeys, []string{"A"}) || !got.HasStdin {
		t.Fatalf("GetJobByID() env keys = %v, has stdin = %v", got.EnvKeys, got.HasStdin)
	}

	missing := "00000000-0000-4000-8000-000000000000"
	if _, err := st.GetJobByID(ctx, missing); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetJobByID(unknown) error = %v, want ErrNotFound", err)
	}

	malformed := []string{
		"",
		"not-a-uuid",
		"1234",
		"00000000-0000-4000-8000-00000000000g",
		"00000000000040008000000000000000",
	}
	for _, id := range malformed {
		t.Run("malformed/"+id, func(t *testing.T) {
			if _, err := st.GetJobByID(ctx, id); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("GetJobByID(%q) error = %v, want ErrNotFound", id, err)
			}
		})
	}
}

func TestQueuedStartedAtConstraint(t *testing.T) {
	testutil.NewDB(t)
	ids := testutil.SeedJobs(t, 1)
	if _, err := testutil.ExecAdmin(t,
		`update jobs set started_at = now() where id = $1::uuid`, ids[0]); err == nil {
		t.Fatal("queued job accepted a non-null started_at")
	} else if !strings.Contains(err.Error(), "jobs_queued_not_started") {
		t.Fatalf("update error = %v, want jobs_queued_not_started constraint", err)
	}
}

func TestSubmitJobConcurrentIdempotency(t *testing.T) {
	st := testutil.NewDB(t)
	tenantID := testutil.SeedTenant(t)
	params := newParams(tenantID, "concurrent-key")

	const workers = 10
	type result struct {
		job     store.Job
		created bool
		err     error
	}
	results := make([]result, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			job, created, err := st.SubmitJob(context.Background(), params)
			results[i] = result{job: job, created: created, err: err}
		}(i)
	}
	wg.Wait()

	createdCount := 0
	jobID := ""
	for i, res := range results {
		if res.err != nil {
			t.Fatalf("worker %d: SubmitJob() error = %v", i, res.err)
		}
		if res.created {
			createdCount++
		}
		if jobID == "" {
			jobID = res.job.ID
		}
		if res.job.ID != jobID {
			t.Fatalf("worker %d: job id = %q, want %q", i, res.job.ID, jobID)
		}
	}
	if createdCount != 1 {
		t.Fatalf("created count = %d, want exactly 1", createdCount)
	}
}

func newParams(tenantID, key string) store.SubmitParams {
	return store.SubmitParams{
		TenantID:       tenantID,
		IdempotencyKey: key,
		PayloadHash:    sha256.Sum256([]byte(key + "|payload")),
		Image:          "alpine@sha256:" + strings.Repeat("a", 64),
		Argv:           []string{"sh", "-c", "true"},
		Env:            map[string]string{"B": "2", "A": "1"},
		TimeoutSeconds: 300,
		CPUMillis:      500,
		MemoryMB:       512,
		PIDsLimit:      128,
		MaxAttempts:    2,
	}
}
