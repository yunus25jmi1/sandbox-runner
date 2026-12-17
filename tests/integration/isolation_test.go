//go:build integration

package integration_test

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"sandbox-runner/internal/store"
	"sandbox-runner/internal/testutil"
)

func TestOOMKilled(t *testing.T) {
	image := isolationImage(t)
	st := testutil.NewDB(t)
	tenantID := testutil.SeedTenant(t)

	cmd, stderr, metricsURL := startIsolationWorker(t, 1)
	job := submitIsolationJob(t, st, tenantID, "m2-t5-oom", image,
		[]string{"awk", `BEGIN{while(1){s=s "xxxxxxxxxxxxxxxx"; a[NR++]=s}}`},
		30, 64, 128)

	final := waitForJob(t, st, job.ID, func(job store.Job) bool {
		return job.Status == "failed"
	})
	if final.Attempts != 1 {
		t.Fatalf("oom job attempts = %d, want 1", final.Attempts)
	}
	if final.FailureReason == nil || *final.FailureReason != "oom_killed" {
		t.Fatalf("oom job failure_reason = %v, want oom_killed", final.FailureReason)
	}
	if final.ExitCode != nil {
		t.Fatalf("oom job exit_code = %v, want nil", final.ExitCode)
	}
	waitForMetrics(t, metricsURL,
		"sandbox_jobs_claimed_total",
		`sandbox_job_failures_total{failure_reason="oom_killed"}`,
	)
	assertWorkerAlive(t, cmd, metricsURL)
	stopAndCheckWorker(t, cmd, stderr)
	assertNoSandboxContainers(t)
}

func TestForkBombIsolated(t *testing.T) {
	image := isolationImage(t)
	st := testutil.NewDB(t)
	tenantID := testutil.SeedTenant(t)

	cmd, stderr, metricsURL := startIsolationWorker(t, 1)
	job := submitIsolationJob(t, st, tenantID, "m2-t5-fork-bomb", image,
		[]string{"sh", "-c", "f(){ f | f & }; f; exec sleep 60"},
		5, 128, 32)

	final := waitForJob(t, st, job.ID, func(job store.Job) bool {
		return job.Status == "failed"
	})
	if final.Attempts != 1 {
		t.Fatalf("fork bomb attempts = %d, want 1", final.Attempts)
	}
	reason := assertForkBombReason(t, final)
	waitForMetrics(t, metricsURL,
		"sandbox_jobs_claimed_total",
		fmt.Sprintf(`sandbox_job_failures_total{failure_reason=%q}`, reason),
	)
	assertWorkerAlive(t, cmd, metricsURL)
	stopAndCheckWorker(t, cmd, stderr)
	assertNoSandboxContainers(t)
}

func TestConcurrentJobUnaffected(t *testing.T) {
	image := isolationImage(t)
	st := testutil.NewDB(t)
	tenantID := testutil.SeedTenant(t)
	cli := newDockerClient(t)

	cmd, stderr, metricsURL := startIsolationWorker(t, 3)

	healthy := submitIsolationJob(t, st, tenantID, "m2-t5-healthy", image,
		[]string{"sh", "-c", "sleep 1; exit 0"}, 30, 128, 128)
	waitForJob(t, st, healthy.ID, func(job store.Job) bool {
		return job.Status == "running" && job.Attempts == 1
	})
	waitForSandboxContainer(t, cli, healthy.ID, 1, "running")

	oom := submitIsolationJob(t, st, tenantID, "m2-t5-concurrent-oom", image,
		[]string{"awk", `BEGIN{while(1){s=s "xxxxxxxxxxxxxxxx"; a[NR++]=s}}`},
		30, 64, 128)
	forkBomb := submitIsolationJob(t, st, tenantID, "m2-t5-concurrent-fork-bomb", image,
		[]string{"sh", "-c", "f(){ f | f & }; f; exec sleep 60"},
		5, 128, 32)

	healthyFinal := waitForJob(t, st, healthy.ID, func(job store.Job) bool {
		return job.Status == "succeeded"
	})
	if healthyFinal.Attempts != 1 {
		t.Fatalf("healthy job attempts = %d, want 1", healthyFinal.Attempts)
	}
	if healthyFinal.ExitCode == nil || *healthyFinal.ExitCode != 0 {
		t.Fatalf("healthy job exit_code = %v, want 0", healthyFinal.ExitCode)
	}
	if healthyFinal.FailureReason != nil {
		t.Fatalf("healthy job failure_reason = %v, want nil", healthyFinal.FailureReason)
	}
	if healthyFinal.FinishedAt == nil {
		t.Fatal("healthy job finished_at = nil, want set")
	}

	oomFinal := waitForJob(t, st, oom.ID, func(job store.Job) bool {
		return job.Status == "failed"
	})
	if oomFinal.FailureReason == nil || *oomFinal.FailureReason != "oom_killed" {
		t.Fatalf("concurrent oom failure_reason = %v, want oom_killed", oomFinal.FailureReason)
	}
	forkBombFinal := waitForJob(t, st, forkBomb.ID, func(job store.Job) bool {
		return job.Status == "failed"
	})
	reason := assertForkBombReason(t, forkBombFinal)

	waitForMetrics(t, metricsURL,
		"sandbox_jobs_claimed_total 3",
		`sandbox_job_failures_total{failure_reason="oom_killed"}`,
		fmt.Sprintf(`sandbox_job_failures_total{failure_reason=%q}`, reason),
	)
	assertWorkerAlive(t, cmd, metricsURL)
	stopAndCheckWorker(t, cmd, stderr)
	assertNoSandboxContainers(t)
}

func isolationImage(t *testing.T) string {
	t.Helper()
	buildBinaries(t)
	image := "alpine@" + alpineDigest(t)
	pullImage(t, image)
	return image
}

func startIsolationWorker(t *testing.T, concurrency int) (*exec.Cmd, *lockedBuffer, string) {
	t.Helper()
	port := freePort(t)
	env := []string{
		"LEASE_TTL=2s",
		"HEARTBEAT_INTERVAL=500ms",
		"RECLAIM_INTERVAL=500ms",
		"SWEEP_INTERVAL=500ms",
		"WORKER_POLL_INTERVAL=100ms",
		fmt.Sprintf("WORKER_CONCURRENCY=%d", concurrency),
		fmt.Sprintf("WORKER_METRICS_ADDR=127.0.0.1:%d", port),
		"S3_ENDPOINT=",
	}
	cmd, stderr := startWorker(t, env...)
	return cmd, stderr, fmt.Sprintf("http://127.0.0.1:%d/metrics", port)
}

func submitIsolationJob(t *testing.T, st *store.Store, tenantID, key, image string,
	argv []string, timeoutSeconds, memoryMB, pidsLimit int) store.Job {
	t.Helper()
	job, created, err := st.SubmitJob(context.Background(), store.SubmitParams{
		TenantID:       tenantID,
		IdempotencyKey: key,
		PayloadHash:    sha256.Sum256([]byte(key)),
		Image:          image,
		Argv:           argv,
		Env:            map[string]string{},
		TimeoutSeconds: timeoutSeconds,
		CPUMillis:      500,
		MemoryMB:       memoryMB,
		PIDsLimit:      pidsLimit,
		MaxAttempts:    1,
	})
	if err != nil {
		t.Fatalf("SubmitJob(%s) error = %v", key, err)
	}
	if !created {
		t.Fatalf("SubmitJob(%s) created = false, want true", key)
	}
	return job
}

// assertForkBombReason requires timed_out and only tolerates the two daemon
// alternate mappings the plan allows when the pids cgroup kill reports that
// way.
func assertForkBombReason(t *testing.T, job store.Job) string {
	t.Helper()
	if job.FailureReason == nil {
		t.Fatal("fork bomb failure_reason = nil, want timed_out")
	}
	reason := *job.FailureReason
	switch reason {
	case "timed_out":
	case "sandbox_error", "nonzero_exit":
		t.Logf("fork bomb mapped to accepted alternate failure_reason %q", reason)
	default:
		t.Fatalf("fork bomb failure_reason = %q, want timed_out (or accepted daemon alternate)", reason)
	}
	return reason
}

func waitForMetrics(t *testing.T, url string, wants ...string) string {
	t.Helper()
	const timeout = 30 * time.Second
	client := &http.Client{Timeout: 2 * time.Second}
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.Now().Add(timeout)

	var (
		lastErr  error
		lastBody string
		lastCode int
	)
	for {
		resp, err := client.Get(url)
		if err == nil {
			body, readErr := io.ReadAll(resp.Body)
			resp.Body.Close()
			lastCode = resp.StatusCode
			if readErr != nil {
				lastErr = readErr
			} else if resp.StatusCode != http.StatusOK {
				lastErr = fmt.Errorf("status %d", resp.StatusCode)
			} else {
				lastBody = string(body)
				lastErr = nil
				ok := true
				for _, want := range wants {
					if !strings.Contains(lastBody, want) {
						ok = false
						break
					}
				}
				if ok {
					return lastBody
				}
			}
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s to contain %q; last status=%d err=%v body=%q",
				timeout, url, wants, lastCode, lastErr, lastBody)
		}
		<-ticker.C
	}
}

func assertWorkerAlive(t *testing.T, cmd *exec.Cmd, metricsURL string) {
	t.Helper()
	if cmd.ProcessState != nil {
		t.Fatalf("worker process exited before /metrics check: %v", cmd.ProcessState)
	}
	if err := cmd.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("worker process is not alive: %v", err)
	}
	waitForMetrics(t, metricsURL, "sandbox_jobs_claimed_total")
}

func stopAndCheckWorker(t *testing.T, cmd *exec.Cmd, stderr *lockedBuffer) {
	t.Helper()
	stopWorker(t, cmd)
	if strings.Contains(stderr.String(), "DATA RACE") {
		t.Fatalf("worker stderr contains DATA RACE:\n%s", stderr.String())
	}
}
