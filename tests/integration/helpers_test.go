//go:build integration

package integration_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"sandbox-runner/internal/sandbox"
	"sandbox-runner/internal/store"
	"sandbox-runner/internal/testutil"
)

const defaultTestDSN = "postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable"

// TestMain gives the integration package its own scratch database. The real
// workers poll globally for queued jobs, so sharing the default test database
// with package test binaries running in parallel would let them steal each
// other's fixtures.
func TestMain(m *testing.M) {
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		base = defaultTestDSN
	}
	scratchDSN, drop, err := testutil.ScratchDatabase(base, "sandbox_integration_test")
	if err != nil {
		fmt.Fprintf(os.Stderr, "integration tests: scratch database unavailable (%v); using the shared test database\n", err)
		drop = func() {}
	} else if err := os.Setenv("TEST_DATABASE_URL", scratchDSN); err != nil {
		fmt.Fprintf(os.Stderr, "integration tests: set TEST_DATABASE_URL: %v\n", err)
		drop()
		os.Exit(1)
	}
	resolveDockerHost()
	code := m.Run()
	drop()
	os.Exit(code)
}

// resolveDockerHost teaches the Go Docker client the CLI's active context when
// the shell did not export DOCKER_HOST (for example Colima or Docker Desktop).
// client.FromEnv only reads DOCKER_HOST, while the docker CLI reads contexts.
func resolveDockerHost() {
	if os.Getenv("DOCKER_HOST") != "" {
		return
	}
	out, err := exec.Command("docker", "context", "inspect",
		"--format", "{{.Endpoints.docker.Host}}").Output()
	if err != nil {
		return
	}
	host := strings.TrimSpace(string(out))
	if host != "" {
		_ = os.Setenv("DOCKER_HOST", host)
	}
}

func testDSN() string {
	if value := os.Getenv("TEST_DATABASE_URL"); value != "" {
		return value
	}
	return defaultTestDSN
}

type testBinaries struct {
	api    string
	worker string
}

// builtBinaries is populated by buildBinaries. Tests in this package do not run
// in parallel, so startWorker can use the binaries built for the current test.
var builtBinaries testBinaries

// buildBinaries compiles race-enabled API and worker binaries into t.TempDir().
func buildBinaries(t *testing.T) testBinaries {
	t.Helper()
	dir := t.TempDir()
	root := repoRoot(t)

	build := func(name, pkg string, tags ...string) string {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		out := filepath.Join(dir, name)
		args := []string{"build", "-race"}
		if len(tags) > 0 {
			args = append(args, "-tags", strings.Join(tags, ","))
		}
		args = append(args, "-o", out, pkg)
		cmd := exec.CommandContext(ctx, "go", args...)
		cmd.Dir = root
		combined, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go build -race -o %s %s: %v\n%s", out, pkg, err, combined)
		}
		return out
	}

	builtBinaries = testBinaries{
		api: build("api", "./cmd/api"),
		// The local Docker daemon has no gVisor; the integration-tagged worker
		// constructs the runner with runc explicitly.
		worker: build("worker", "./cmd/worker", "integration"),
	}
	return builtBinaries
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed while locating repository root")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("locate go.mod at %s: %v", root, err)
	}
	return root
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// mergeEnv removes keys from base that overrides replaces, then appends the
// overrides so the child observes exactly the requested settings.
func mergeEnv(base, overrides []string) []string {
	replace := make(map[string]bool, len(overrides))
	for _, kv := range overrides {
		key, _, _ := strings.Cut(kv, "=")
		replace[key] = true
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		key, _, _ := strings.Cut(kv, "=")
		if !replace[key] {
			out = append(out, kv)
		}
	}
	return append(out, overrides...)
}

// startWorker launches the built worker binary with DATABASE_URL pointing at
// the integration scratch database and returns the command plus its stderr.
func startWorker(t *testing.T, env ...string) (*exec.Cmd, *lockedBuffer) {
	t.Helper()
	if builtBinaries.worker == "" {
		t.Fatal("startWorker called before buildBinaries")
	}
	overrides := append([]string{"DATABASE_URL=" + testDSN()}, env...)
	stderr := &lockedBuffer{}
	cmd := exec.Command(builtBinaries.worker)
	cmd.Env = mergeEnv(os.Environ(), overrides)
	cmd.Stdout = io.Discard
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start worker: %v", err)
	}
	pid := cmd.Process.Pid
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
		if t.Failed() {
			t.Logf("worker pid %d stderr:\n%s", pid, stderr.String())
		}
	})
	return cmd, stderr
}

// waitForJob polls the job row until predicate is satisfied or the 30s deadline
// expires. It is the only job-waiting primitive for integration proofs.
func waitForJob(t *testing.T, st *store.Store, jobID string, predicate func(store.Job) bool) store.Job {
	t.Helper()
	const timeout = 30 * time.Second
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.Now().Add(timeout)

	var (
		last    store.Job
		lastErr error
	)
	for {
		job, err := st.GetJobByID(context.Background(), jobID)
		if err == nil {
			last = job
			lastErr = nil
			if predicate(job) {
				return job
			}
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for job %s; last=%+v err=%v",
				timeout, jobID, last, lastErr)
		}
		<-ticker.C
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate free port: %v", err)
	}
	defer listener.Close()
	addr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listener address = %T, want *net.TCPAddr", listener.Addr())
	}
	return addr.Port
}

var digestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

var (
	alpineDigestOnce  sync.Once
	alpineDigestValue string
	alpineDigestErr   error
)

// alpineDigest resolves the multi-arch manifest-list digest for alpine:3.20
// once per test process. A hardcoded amd64 digest would break the ARM64 worker
// target.
func alpineDigest(t *testing.T) string {
	t.Helper()
	alpineDigestOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "docker", "buildx", "imagetools", "inspect",
			"--format", "{{.Manifest.Digest}}", "alpine:3.20")
		out, err := cmd.CombinedOutput()
		if err != nil {
			alpineDigestErr = fmt.Errorf("docker buildx imagetools inspect alpine:3.20: %w: %s",
				err, strings.TrimSpace(string(out)))
			return
		}
		digest := strings.TrimSpace(string(out))
		if !digestPattern.MatchString(digest) {
			alpineDigestErr = fmt.Errorf("unexpected alpine:3.20 manifest-list digest %q", digest)
			return
		}
		alpineDigestValue = digest
	})
	if alpineDigestErr != nil {
		t.Fatalf("resolve alpine:3.20 manifest-list digest: %v", alpineDigestErr)
	}
	return alpineDigestValue
}

func pullImage(t *testing.T, ref string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", "pull", ref)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("docker pull %s: %v\n%s", ref, err, out)
	}
}

func newDockerClient(t *testing.T) *client.Client {
	t.Helper()
	cli, err := sandbox.NewClient()
	if err != nil {
		t.Fatalf("create docker client: %v", err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	return cli
}

func jobContainers(t *testing.T, cli *client.Client, jobID string) []container.Summary {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	listed, err := cli.ContainerList(ctx, client.ContainerListOptions{
		All: true,
		Filters: client.Filters{}.
			Add("label", "app=sandbox-runner").
			Add("label", "sandbox.job_id="+jobID),
	})
	if err != nil {
		t.Fatalf("list sandbox containers for job %s: %v", jobID, err)
	}
	return listed.Items
}

func waitForSandboxContainer(t *testing.T, cli *client.Client, jobID string, attempt int, state string) string {
	t.Helper()
	const timeout = 30 * time.Second
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.Now().Add(timeout)
	wantAttempt := strconv.Itoa(attempt)
	for {
		for _, item := range jobContainers(t, cli, jobID) {
			if item.Labels["sandbox.attempt"] == wantAttempt && (state == "" || string(item.State) == state) {
				return item.ID
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for job %s attempt %d container in state %q; containers=%+v",
				timeout, jobID, attempt, state, jobContainers(t, cli, jobID))
		}
		<-ticker.C
	}
}

func assertNoSandboxContainers(t *testing.T) {
	t.Helper()
	cli := newDockerClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	listed, err := cli.ContainerList(ctx, client.ContainerListOptions{
		All:     true,
		Filters: client.Filters{}.Add("label", "app=sandbox-runner"),
	})
	if err != nil {
		t.Fatalf("list sandbox containers: %v", err)
	}
	if len(listed.Items) == 0 {
		return
	}
	details := make([]string, 0, len(listed.Items))
	for _, item := range listed.Items {
		details = append(details, fmt.Sprintf("%s status=%q labels=%v",
			item.ID, item.Status, item.Labels))
	}
	t.Fatalf("expected zero sandbox containers, found %d: %s",
		len(listed.Items), strings.Join(details, "; "))
}

type dockerEvent struct {
	Action   string
	ActorID  string
	JobID    string
	Attempt  string
	TimeNano int64
}

type eventCollector struct {
	mu       sync.Mutex
	events   []dockerEvent
	err      error
	cancel   context.CancelFunc
	done     chan struct{}
	stopOnce sync.Once
}

// startDockerEvents subscribes before any worker starts so create/start/destroy
// ordering for target containers is captured without polling races.
func startDockerEvents(t *testing.T) *eventCollector {
	t.Helper()
	cli, err := sandbox.NewClient()
	if err != nil {
		t.Fatalf("create docker events client: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	result := cli.Events(ctx, client.EventsListOptions{
		Filters: client.Filters{}.
			Add("type", "container").
			Add("label", "app=sandbox-runner"),
	})
	collector := &eventCollector{
		cancel: func() {
			cancel()
			_ = cli.Close()
		},
		done: make(chan struct{}),
	}
	go func() {
		defer close(collector.done)
		for {
			select {
			case msg, ok := <-result.Messages:
				if !ok {
					return
				}
				collector.mu.Lock()
				collector.events = append(collector.events, dockerEvent{
					Action:   string(msg.Action),
					ActorID:  msg.Actor.ID,
					JobID:    msg.Actor.Attributes["sandbox.job_id"],
					Attempt:  msg.Actor.Attributes["sandbox.attempt"],
					TimeNano: msg.TimeNano,
				})
				collector.mu.Unlock()
			case err, ok := <-result.Err:
				if ok && err != nil &&
					!errors.Is(err, context.Canceled) && !errors.Is(err, io.EOF) {
					collector.mu.Lock()
					collector.err = err
					collector.mu.Unlock()
				}
				return
			}
		}
	}()
	t.Cleanup(func() { collector.stop(t) })
	return collector
}

func (c *eventCollector) snapshot() []dockerEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]dockerEvent(nil), c.events...)
}

func (c *eventCollector) waitFor(t *testing.T, condition func([]dockerEvent) bool) []dockerEvent {
	t.Helper()
	const timeout = 30 * time.Second
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.Now().Add(timeout)
	for {
		events := c.snapshot()
		if condition(events) {
			return events
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for docker events; got %+v", timeout, events)
		}
		<-ticker.C
	}
}

func (c *eventCollector) stop(t *testing.T) {
	c.stopOnce.Do(func() {
		c.cancel()
		select {
		case <-c.done:
		case <-time.After(5 * time.Second):
			t.Errorf("docker events collector did not stop within 5s")
		}
		c.mu.Lock()
		err := c.err
		c.mu.Unlock()
		if err != nil {
			t.Errorf("docker events stream error: %v", err)
		}
	})
}
