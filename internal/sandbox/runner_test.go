package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

func testSpec() Spec {
	return Spec{
		Image:     "alpine@sha256:0000000000000000000000000000000000000000000000000000000000000000",
		Argv:      []string{"sh", "-c", "cat"},
		Env:       []string{"JOB=42"},
		Stdin:     []byte("hello\n"),
		Timeout:   5 * time.Second,
		CPUMillis: 500,
		MemoryMB:  128,
		PIDsLimit: 64,
		JobID:     "job-1",
		Attempt:   3,
	}
}

// TestConfigIsolation asserts every control in docs/spec.md §9 from the pure
// builder, plus every label Sweep and the reaper rely on.
func TestConfigIsolation(t *testing.T) {
	spec := testSpec()
	createdAt := time.Unix(1_700_000_000, 0)
	cfg, host := config(spec, "runsc", createdAt)

	if host.Init == nil {
		t.Fatal("init is nil")
	}
	if host.Resources.PidsLimit == nil {
		t.Fatal("pids limit is nil")
	}

	checks := []struct {
		name string
		got  any
		want any
	}{
		{"image", cfg.Image, spec.Image},
		{"command", cfg.Cmd, spec.Argv},
		{"environment", cfg.Env, spec.Env},
		{"user", cfg.User, "65534:65534"},
		{"stdin attached", cfg.AttachStdin, true},
		{"stdout attached", cfg.AttachStdout, true},
		{"stderr attached", cfg.AttachStderr, true},
		{"stdin open", cfg.OpenStdin, true},
		{"stdin once", cfg.StdinOnce, true},
		{"no tty", cfg.Tty, false},
		{"labels", cfg.Labels, map[string]string{
			"app":              "sandbox-runner",
			"sandbox.job_id":   "job-1",
			"sandbox.attempt":  "3",
			"sandbox.deadline": "1700000035",
		}},
		{"runtime", host.Runtime, "runsc"},
		{"network none", string(host.NetworkMode), "none"},
		{"readonly rootfs", host.ReadonlyRootfs, true},
		{"cap drop", host.CapDrop, []string{"ALL"}},
		{"cap add", host.CapAdd, []string(nil)},
		{"no new privileges", host.SecurityOpt, []string{"no-new-privileges:true"}},
		{"auto remove", host.AutoRemove, false},
		{"init", *host.Init, true},
		{"tmpfs", host.Tmpfs, map[string]string{"/tmp": "rw,noexec,nosuid,size=64m"}},
		{"log driver", host.LogConfig.Type, "none"},
		{"memory", host.Resources.Memory, int64(128 << 20)},
		{"memory swap equals memory", host.Resources.MemorySwap, host.Resources.Memory},
		{"nano cpus", host.Resources.NanoCPUs, int64(500_000_000)},
		{"pids limit", *host.Resources.PidsLimit, int64(64)},
		{"no binds", len(host.Binds), 0},
		{"no mounts", len(host.Mounts), 0},
		{"no devices", len(host.Resources.Devices), 0},
		{"no device requests", len(host.Resources.DeviceRequests), 0},
		{"no port bindings", len(host.PortBindings), 0},
		{"no published ports", host.PublishAllPorts, false},
		{"not privileged", host.Privileged, false},
		{"no exposed ports", len(cfg.ExposedPorts), 0},
	}

	for _, check := range checks {
		t.Run(check.name, func(t *testing.T) {
			if !reflect.DeepEqual(check.got, check.want) {
				t.Fatalf("got %#v, want %#v", check.got, check.want)
			}
		})
	}
}

// TestConfigIsPure asserts the builder does not share or mutate caller state.
func TestConfigIsPure(t *testing.T) {
	spec := testSpec()
	want := testSpec()

	createdAt := time.Unix(1_700_000_000, 0)
	firstCfg, firstHost := config(spec, "runsc", createdAt)
	secondCfg, secondHost := config(spec, "runsc", createdAt)

	if !reflect.DeepEqual(firstCfg, secondCfg) || !reflect.DeepEqual(firstHost, secondHost) {
		t.Fatal("config returned different results for the same spec")
	}
	if !reflect.DeepEqual(spec, want) {
		t.Fatalf("config mutated the spec: got %#v, want %#v", spec, want)
	}
}

// TestConfigDeadlineLabel asserts the hard deadline is creation + timeout +
// grace, including the max-timeout fallback for a non-positive timeout.
func TestConfigDeadlineLabel(t *testing.T) {
	createdAt := time.Unix(1_700_000_000, 0)
	tests := []struct {
		name    string
		timeout time.Duration
		want    time.Time
	}{
		{name: "positive timeout", timeout: 5 * time.Second, want: createdAt.Add(5*time.Second + deadlineGrace)},
		{name: "zero timeout falls back to max", timeout: 0, want: createdAt.Add(maxRunTimeout + deadlineGrace)},
		{name: "negative timeout falls back to max", timeout: -time.Second, want: createdAt.Add(maxRunTimeout + deadlineGrace)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := testSpec()
			spec.Timeout = tt.timeout
			cfg, _ := config(spec, "runsc", createdAt)
			want := strconv.FormatInt(tt.want.Unix(), 10)
			if got := cfg.Labels["sandbox.deadline"]; got != want {
				t.Fatalf("sandbox.deadline = %q, want %q", got, want)
			}
		})
	}
}

// TestResultPrecedence covers the six combinations that decide failure_reason.
func TestResultPrecedence(t *testing.T) {
	dockerErr := errors.New("docker unavailable")
	timedOut := FailureTimedOut
	oomKilled := FailureOOMKilled
	nonzero := FailureNonzeroExit
	sandboxErr := FailureSandboxError

	tests := []struct {
		name   string
		result Result
		want   *string
	}{
		{
			name:   "timeout wins over oom and nonzero",
			result: Result{TimedOut: true, OOMKilled: true, ExitCode: 137, Err: dockerErr},
			want:   &timedOut,
		},
		{
			name:   "oom wins over nonzero",
			result: Result{OOMKilled: true, ExitCode: 137, Err: dockerErr},
			want:   &oomKilled,
		},
		{
			name:   "clean exit",
			result: Result{ExitCode: 0},
			want:   nil,
		},
		{
			name:   "nonzero exit",
			result: Result{ExitCode: 2},
			want:   &nonzero,
		},
		{
			name:   "docker error with zero exit",
			result: Result{ExitCode: 0, Err: dockerErr},
			want:   &sandboxErr,
		},
		{
			name:   "docker error after nonzero exit reports exit",
			result: Result{ExitCode: 2, Err: dockerErr},
			want:   &nonzero,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := test.result.FailureReason()
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("FailureReason() = %v, want %v", deref(got), deref(test.want))
			}
		})
	}
}

func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

// TestCleanupContextSurvivesCancelledParent guards the cleanup path: the run
// context has already expired when kill, inspect, and remove execute.
func TestCleanupContextSurvivesCancelledParent(t *testing.T) {
	parent, cancelParent := context.WithCancel(context.Background())
	cancelParent()

	ctx, cancel := cleanupContext(parent)
	defer cancel()

	if err := ctx.Err(); err != nil {
		t.Fatalf("cleanup context is already done: %v", err)
	}
	select {
	case <-ctx.Done():
		t.Fatal("cleanup context followed the cancelled parent")
	default:
	}

	deadline, ok := ctx.Deadline()
	if !ok {
		t.Fatal("cleanup context has no deadline")
	}
	if remaining := time.Until(deadline); remaining > cleanupTimeout || remaining <= 0 {
		t.Fatalf("cleanup deadline = %v, want <= %v", remaining, cleanupTimeout)
	}
}

// TestRunnerUsesConstructorRuntime asserts the runtime passed to NewRunner is
// the one sent as HostConfig.Runtime on container create.
func TestRunnerUsesConstructorRuntime(t *testing.T) {
	var (
		mu      sync.Mutex
		created container.HostConfig
	)
	cli := newTestDockerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/images/"):
			_, _ = w.Write([]byte(`{"Id":"sha256:` + strings.Repeat("a", 64) + `"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/containers/create"):
			var request struct {
				HostConfig container.HostConfig `json:"HostConfig"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"message":"bad request"}`))
				return
			}
			mu.Lock()
			created = request.HostConfig
			mu.Unlock()
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"create stopped by test"}`))
		default:
			http.NotFound(w, r)
		}
	}))

	runner := NewRunner(cli, "runsc")
	_, err := runner.Run(context.Background(), Spec{
		Image:   "alpine@sha256:" + strings.Repeat("a", 64),
		Timeout: time.Second,
		JobID:   "job-1",
		Attempt: 1,
	})
	if err == nil {
		t.Fatal("Run succeeded despite container create failure")
	}

	mu.Lock()
	got := created.Runtime
	mu.Unlock()
	if got != "runsc" {
		t.Fatalf("HostConfig.Runtime = %q, want %q", got, "runsc")
	}
}

// TestRequireRuntime covers a daemon that has the runtime and one whose
// RuntimeList omits runsc.
func TestRequireRuntime(t *testing.T) {
	tests := []struct {
		name       string
		runtime    string
		body       string
		wantErr    string
		wantInList string
	}{
		{
			name:    "registered runtime",
			runtime: "runsc",
			body:    `{"Runtimes":{"runsc":{"path":"runsc"},"runc":{"path":"runc"}}}`,
		},
		{
			name:       "runsc omitted",
			runtime:    "runsc",
			body:       `{"Runtimes":{"runc":{"path":"runc"}}}`,
			wantErr:    `docker runtime "runsc" is not registered`,
			wantInList: "runc",
		},
		{
			name:    "empty runtime name",
			runtime: "",
			body:    `{"Runtimes":{"runc":{"path":"runc"}}}`,
			wantErr: "sandbox runtime name is required",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cli := newTestDockerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !strings.HasSuffix(r.URL.Path, "/info") {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(test.body))
			}))

			err := RequireRuntime(context.Background(), cli, test.runtime)
			if test.wantErr == "" {
				if err != nil {
					t.Fatalf("RequireRuntime() error = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("RequireRuntime() error = nil, want %q", test.wantErr)
			}
			if !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("RequireRuntime() error = %q, want it to contain %q", err, test.wantErr)
			}
			if test.wantInList != "" && !strings.Contains(err.Error(), test.wantInList) {
				t.Fatalf("RequireRuntime() error = %q, want it to list %q", err, test.wantInList)
			}
		})
	}
}

// TestDrainWaitReleasesBlockedResultSend guards the early-exit select paths:
// ContainerWait sends its response on an unbuffered Result channel, so an
// abandoned wait must still receive that send or the client goroutine and its
// HTTP response leak.
func TestDrainWaitReleasesBlockedResultSend(t *testing.T) {
	result := make(chan container.WaitResponse)
	errC := make(chan error, 1)
	delivered := make(chan struct{})
	go func() {
		result <- container.WaitResponse{StatusCode: 7}
		close(delivered)
	}()

	drainWait(client.ContainerWaitResult{Result: result, Error: errC})

	select {
	case <-delivered:
	case <-time.After(5 * time.Second):
		t.Fatal("drainWait did not receive the blocked ContainerWait result")
	}
}

// TestDrainCutoffToleratesTruncatedStream guards finding 8: cutting the attach
// stream off at drainTimeout can land mid-frame, which must not turn a clean
// exit into sandbox_error.
func TestDrainCutoffToleratesTruncatedStream(t *testing.T) {
	stream := append(frame(streamStdout, []byte("complete")), frame(streamStdout, []byte("cut off"))[:frameHeaderLen+2]...)
	var stdout, stderr bytes.Buffer
	demuxErr := demux(bytes.NewReader(stream), &stdout, &stderr)
	if demuxErr == nil {
		t.Fatal("demux accepted a truncated frame")
	}

	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "truncated demux error", err: demuxErr, want: true},
		{name: "eof", err: io.EOF, want: true},
		{name: "unexpected eof", err: io.ErrUnexpectedEOF, want: true},
		{name: "net closed", err: net.ErrClosed, want: true},
		{name: "wrapped closed", err: fmt.Errorf("read: %w", net.ErrClosed), want: true},
		{name: "other error", err: errors.New("read frame header: connection reset"), want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := drainCutoff(tt.err); got != tt.want {
				t.Fatalf("drainCutoff(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}
