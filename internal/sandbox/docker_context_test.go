package sandbox

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/client"
)

type deadlineRecorder struct {
	mu   sync.Mutex
	seen map[string]bool
}

func newDeadlineRecorder() *deadlineRecorder {
	return &deadlineRecorder{seen: make(map[string]bool)}
}

func (d *deadlineRecorder) record(r *http.Request) {
	_, hasDeadline := r.Context().Deadline()
	d.mu.Lock()
	d.seen[r.Method+" "+r.URL.Path] = hasDeadline
	d.mu.Unlock()
}

func (d *deadlineRecorder) deadlineFor(t *testing.T, method, pathContains string) bool {
	t.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	for key, hasDeadline := range d.seen {
		if strings.HasPrefix(key, method+" ") && strings.Contains(key, pathContains) {
			return hasDeadline
		}
	}
	t.Fatalf("no %s request matching %q recorded; saw %v", method, pathContains, d.seen)
	return false
}

func newTestDockerClient(t *testing.T, handler http.Handler, opts ...client.Opt) *client.Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	all := []client.Opt{
		client.WithHost("http://" + server.Listener.Addr().String()),
		client.WithAPIVersion("1.57"),
	}
	all = append(all, opts...)
	cli, err := client.New(all...)
	if err != nil {
		t.Fatalf("create Docker client: %v", err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	return cli
}

// TestRunImageInspectHasDeadline guards the run path's first Docker call: a
// caller context without a deadline (the worker uses WithoutCancel) still sees
// a bounded ImageInspect request.
func TestRunImageInspectHasDeadline(t *testing.T) {
	recorder := newDeadlineRecorder()
	cli := newTestDockerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"No such image"}`))
	}), client.WithHTTPRequestHook(func(req *http.Request) error {
		recorder.record(req)
		return nil
	}))

	runner := NewRunner(cli, "runsc")
	_, err := runner.Run(context.Background(), Spec{
		Image:   "alpine@sha256:" + strings.Repeat("a", 64),
		Timeout: time.Second,
		JobID:   "job-1",
		Attempt: 1,
	})
	if err == nil {
		t.Fatal("Run succeeded for a missing image")
	}
	if !recorder.deadlineFor(t, http.MethodGet, "/images/") {
		t.Fatal("ImageInspect request had no deadline")
	}
}

// TestSweepDockerCallsHaveDeadline guards both Docker calls in Sweep: worker
// sweeps pass long-lived contexts, so the sandbox layer must bound list/remove.
func TestSweepDockerCallsHaveDeadline(t *testing.T) {
	recorder := newDeadlineRecorder()
	cli := newTestDockerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/containers/json"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"Id":"ctr-1","Labels":{"app":"sandbox-runner","sandbox.job_id":"job-1","sandbox.attempt":"1"}}]`))
		case r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/containers/"):
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}), client.WithHTTPRequestHook(func(req *http.Request) error {
		recorder.record(req)
		return nil
	}))

	runner := NewRunner(cli, "runsc")
	if err := runner.Sweep(context.Background(), func(ContainerRef) (bool, error) {
		return false, nil
	}); err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if !recorder.deadlineFor(t, http.MethodGet, "/containers/json") {
		t.Fatal("ContainerList request had no deadline")
	}
	if !recorder.deadlineFor(t, http.MethodDelete, "/containers/") {
		t.Fatal("ContainerRemove request had no deadline")
	}
}
