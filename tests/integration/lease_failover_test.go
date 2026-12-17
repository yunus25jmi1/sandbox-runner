//go:build integration

package integration_test

import (
	"context"
	"crypto/sha256"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"sandbox-runner/internal/store"
	"sandbox-runner/internal/testutil"
)

func TestWorkerSIGKILLLeaseFailover(t *testing.T) {
	buildBinaries(t)
	image := "alpine@" + alpineDigest(t)
	pullImage(t, image)

	st := testutil.NewDB(t)
	tenantID := testutil.SeedTenant(t)
	job, created, err := st.SubmitJob(context.Background(), store.SubmitParams{
		TenantID:       tenantID,
		IdempotencyKey: "m2-t4-sigkill-lease-failover",
		PayloadHash:    sha256.Sum256([]byte("m2-t4-sigkill-lease-failover")),
		Image:          image,
		Argv:           []string{"sh", "-c", "sleep 5"},
		Env:            map[string]string{},
		TimeoutSeconds: 30,
		CPUMillis:      500,
		MemoryMB:       512,
		PIDsLimit:      128,
		MaxAttempts:    2,
	})
	if err != nil {
		t.Fatalf("SubmitJob() error = %v", err)
	}
	if !created {
		t.Fatal("SubmitJob() created = false, want true")
	}
	jobID := job.ID

	cli := newDockerClient(t)
	events := startDockerEvents(t)

	workerEnv := []string{
		"LEASE_TTL=2s",
		"HEARTBEAT_INTERVAL=500ms",
		"RECLAIM_INTERVAL=500ms",
		"SWEEP_INTERVAL=500ms",
		"WORKER_POLL_INTERVAL=100ms",
		"WORKER_METRICS_ADDR=127.0.0.1:0",
		"S3_ENDPOINT=",
	}

	// 1. Worker 1 claims the job and starts attempt 1.
	cmd1, _ := startWorker(t, workerEnv...)
	running1 := waitForJob(t, st, jobID, func(job store.Job) bool {
		return job.Status == "running" && job.Attempts == 1
	})
	if running1.StartedAt == nil {
		t.Fatal("attempt 1 running job has nil started_at")
	}
	attempt1ID := waitForSandboxContainer(t, cli, jobID, 1, "running")

	// 2. SIGKILL Worker 1. No graceful shutdown or cleanup runs in the process.
	if err := cmd1.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatalf("send SIGKILL to worker 1 (pid %d): %v", cmd1.Process.Pid, err)
	}
	if err := cmd1.Wait(); err == nil {
		t.Fatal("worker 1 exited cleanly after SIGKILL, want killed process")
	}
	stillThere := false
	for _, item := range jobContainers(t, cli, jobID) {
		if item.ID == attempt1ID {
			stillThere = true
			break
		}
	}
	if !stillThere {
		t.Fatalf("attempt-1 container %s disappeared after SIGKILL; want orphaned container for worker 2 to sweep", attempt1ID)
	}

	// 3-4. Worker 2 starts, reclaims the expired lease, and executes attempt 2.
	cmd2, stderr2 := startWorker(t, workerEnv...)
	waitForJob(t, st, jobID, func(job store.Job) bool {
		return job.Status == "running" && job.Attempts == 2
	})
	attempt2ID := waitForSandboxContainer(t, cli, jobID, 2, "running")
	if attempt2ID == attempt1ID {
		t.Fatalf("attempt-2 container ID %s equals attempt-1 ID", attempt2ID)
	}
	for _, item := range jobContainers(t, cli, jobID) {
		if item.ID == attempt1ID {
			t.Fatalf("attempt-1 container %s is still present after worker 2 claimed attempt 2", attempt1ID)
		}
	}

	final := waitForJob(t, st, jobID, func(job store.Job) bool {
		return job.Status == "succeeded" && job.Attempts == 2
	})
	if final.ExitCode == nil || *final.ExitCode != 0 {
		t.Fatalf("final exit_code = %v, want 0", final.ExitCode)
	}
	if final.FailureReason != nil {
		t.Fatalf("final failure_reason = %v, want nil", final.FailureReason)
	}
	if final.FinishedAt == nil {
		t.Fatal("final finished_at = nil, want set")
	}
	if final.MaxAttempts != 2 {
		t.Fatalf("final max_attempts = %d, want 2", final.MaxAttempts)
	}

	// 5. The claim-path sweep removed attempt 1 before runner.Run created
	// attempt 2. Capture Docker's event ordering for the job's containers.
	snapshot := events.waitFor(t, func(all []dockerEvent) bool {
		return eventIndex(all, jobID, "1", "start") >= 0 &&
			removalIndex(all, jobID, "1") >= 0 &&
			eventIndex(all, jobID, "2", "create") >= 0 &&
			eventIndex(all, jobID, "2", "start") >= 0 &&
			removalIndex(all, jobID, "2") >= 0
	})
	destroy1 := removalIndex(snapshot, jobID, "1")
	create2 := eventIndex(snapshot, jobID, "2", "create")
	if destroy1 >= create2 {
		t.Fatalf("attempt-1 destroy event #%d did not precede attempt-2 create event #%d: %+v",
			destroy1, create2, snapshot)
	}

	// Stop worker 2 cleanly so race detector output is complete before reading.
	stopWorker(t, cmd2)
	events.stop(t)

	// 6. Worker 2's stderr must contain no race report.
	if strings.Contains(stderr2.String(), "DATA RACE") {
		t.Fatalf("worker 2 stderr contains DATA RACE:\n%s", stderr2.String())
	}
	assertNoSandboxContainers(t)
}

func stopWorker(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("send SIGTERM to worker (pid %d): %v", cmd.Process.Pid, err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("worker exited with error after SIGTERM: %v", err)
		}
	case <-time.After(15 * time.Second):
		_ = cmd.Process.Kill()
		<-done
		t.Fatal("worker did not exit within 15s after SIGTERM")
	}
}

func eventIndex(events []dockerEvent, jobID, attempt, action string) int {
	for i, event := range events {
		if event.JobID == jobID && event.Attempt == attempt && event.Action == action {
			return i
		}
	}
	return -1
}

func removalIndex(events []dockerEvent, jobID, attempt string) int {
	for i, event := range events {
		if event.JobID != jobID || event.Attempt != attempt {
			continue
		}
		if event.Action == "destroy" || event.Action == "remove" {
			return i
		}
	}
	return -1
}
