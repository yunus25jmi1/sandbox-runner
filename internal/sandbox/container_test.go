package sandbox

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/containerd/errdefs"
)

type fakeContainers struct {
	refs       []ContainerRef
	removed    []string
	keepErr    error
	removeErrs map[string]error
}

func (f *fakeContainers) ListContainers(context.Context) ([]ContainerRef, error) {
	return f.refs, nil
}

func (f *fakeContainers) RemoveContainer(_ context.Context, id string) error {
	if err := f.removeErrs[id]; err != nil {
		return err
	}
	f.removed = append(f.removed, id)
	return nil
}

// TestSweepKeep asserts Sweep removes exactly the containers the keep
// predicate rejects and leaves the rest alone.
func TestSweepKeep(t *testing.T) {
	fake := &fakeContainers{refs: []ContainerRef{
		{ID: "ctr-a1", JobID: "job-a", Attempt: 1},
		{ID: "ctr-b2", JobID: "job-b", Attempt: 2},
		{ID: "ctr-a3", JobID: "job-a", Attempt: 3},
	}}

	err := sweep(context.Background(), fake, func(ref ContainerRef) (bool, error) {
		return ref.JobID == "job-a" && ref.Attempt == 3, nil
	})
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}

	want := []string{"ctr-a1", "ctr-b2"}
	if !reflect.DeepEqual(fake.removed, want) {
		t.Fatalf("removed = %v, want %v", fake.removed, want)
	}
}

// TestSweepToleratesNotFoundOnRemove guards the concurrent-sweep race: a
// container already removed by another sweeper is success, not a batch abort.
func TestSweepToleratesNotFoundOnRemove(t *testing.T) {
	fake := &fakeContainers{
		refs: []ContainerRef{
			{ID: "ctr-gone", JobID: "job-a", Attempt: 1},
			{ID: "ctr-live", JobID: "job-b", Attempt: 1},
		},
		removeErrs: map[string]error{
			"ctr-gone": fmt.Errorf("remove container: %w", errdefs.ErrNotFound),
		},
	}

	err := sweep(context.Background(), fake, func(ContainerRef) (bool, error) {
		return false, nil
	})
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if !reflect.DeepEqual(fake.removed, []string{"ctr-live"}) {
		t.Fatalf("removed = %v, want [ctr-live]", fake.removed)
	}
}

// TestRemoveContainerNotFoundClass confirms the Docker client's 404 remove
// error satisfies the NotFound classifier used by sweep and Runner.Run.
func TestRemoveContainerNotFoundClass(t *testing.T) {
	cli := newTestDockerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"No such container: ctr-gone"}`))
	}))

	err := dockerContainers{cli: cli}.RemoveContainer(context.Background(), "ctr-gone")
	if err == nil {
		t.Fatal("RemoveContainer() succeeded for a 404")
	}
	if !isDockerNotFound(err) {
		t.Fatalf("RemoveContainer() error = %v, want the Docker NotFound class", err)
	}
}

func TestSweepKeepErrorStopsSweep(t *testing.T) {
	fake := &fakeContainers{refs: []ContainerRef{
		{ID: "ctr-a1", JobID: "job-a", Attempt: 1},
		{ID: "ctr-a2", JobID: "job-a", Attempt: 2},
	}}
	keepErr := errors.New("store unavailable")

	err := sweep(context.Background(), fake, func(ContainerRef) (bool, error) {
		return false, keepErr
	})
	if !errors.Is(err, keepErr) {
		t.Fatalf("sweep error = %v, want wrap of %v", err, keepErr)
	}
	if len(fake.removed) != 0 {
		t.Fatalf("removed = %v, want none", fake.removed)
	}
}

// TestDockerListContainersMalformedAttemptLabel guards ListContainers against
// one bad container aborting the whole sweep: a missing or unparseable
// sandbox.attempt label yields the safe sentinel Attempt -1 so the keep
// predicate rejects and removes it, while valid containers are still listed.
func TestDockerListContainersMalformedAttemptLabel(t *testing.T) {
	tests := []struct {
		name      string
		labels    string
		wantRef   ContainerRef
		wantJobID string
	}{
		{
			name:      "unparseable attempt",
			labels:    `{"app":"sandbox-runner","sandbox.job_id":"job-bad","sandbox.attempt":"not-a-number"}`,
			wantRef:   ContainerRef{ID: "ctr-bad", JobID: "job-bad", Attempt: -1},
			wantJobID: "job-bad",
		},
		{
			name:      "missing attempt",
			labels:    `{"app":"sandbox-runner","sandbox.job_id":"job-bad"}`,
			wantRef:   ContainerRef{ID: "ctr-bad", JobID: "job-bad", Attempt: -1},
			wantJobID: "job-bad",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := `[` +
				`{"Id":"ctr-bad","Labels":` + tt.labels + `},` +
				`{"Id":"ctr-good","Labels":{"app":"sandbox-runner","sandbox.job_id":"job-good","sandbox.attempt":"2","sandbox.deadline":"1700000035"}}` +
				`]`
			var deleted []string
			cli := newTestDockerClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/containers/json"):
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(body))
				case r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/containers/"):
					deleted = append(deleted, r.URL.Path[strings.LastIndex(r.URL.Path, "/containers/")+len("/containers/"):])
					w.WriteHeader(http.StatusNoContent)
				default:
					http.NotFound(w, r)
				}
			}))

			containers := dockerContainers{cli: cli}
			refs, err := containers.ListContainers(context.Background())
			if err != nil {
				t.Fatalf("ListContainers() error = %v, want nil", err)
			}
			wantRefs := []ContainerRef{
				tt.wantRef,
				{ID: "ctr-good", JobID: "job-good", Attempt: 2, Deadline: "1700000035"},
			}
			if !reflect.DeepEqual(refs, wantRefs) {
				t.Fatalf("ListContainers() = %+v, want %+v", refs, wantRefs)
			}

			// The keep predicate mirrors the worker: only a positive live
			// attempt is kept, so the -1 sentinel is swept.
			if err := sweep(context.Background(), containers, func(ref ContainerRef) (bool, error) {
				return ref.JobID == "job-good" && ref.Attempt == 2, nil
			}); err != nil {
				t.Fatalf("sweep() error = %v", err)
			}
			if !reflect.DeepEqual(deleted, []string{"ctr-bad"}) {
				t.Fatalf("deleted containers = %v, want [ctr-bad]", deleted)
			}
		})
	}
}

// TestDeadlineExpired covers the reaper predicate: only a parseable positive
// epoch at or before now is expired.
func TestDeadlineExpired(t *testing.T) {
	now := time.Unix(1_700_000_100, 0)
	tests := []struct {
		name     string
		deadline string
		want     bool
	}{
		{name: "before deadline", deadline: "1700000130", want: false},
		{name: "at deadline", deadline: "1700000100", want: true},
		{name: "after deadline", deadline: "1700000099", want: true},
		{name: "missing label", deadline: "", want: false},
		{name: "non-numeric label", deadline: "not-a-number", want: false},
		{name: "zero epoch", deadline: "0", want: false},
		{name: "negative epoch", deadline: "-1", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ref := ContainerRef{ID: "ctr-1", JobID: "job-1", Attempt: 1, Deadline: tt.deadline}
			if got := deadlineExpired(ref, now); got != tt.want {
				t.Fatalf("deadlineExpired(%q, now) = %v, want %v", tt.deadline, got, tt.want)
			}
		})
	}
}

// TestReapExpiredLoop asserts the reaper removes expired containers, ignores
// live and unlabeled containers, and treats NotFound on remove as success.
func TestReapExpiredLoop(t *testing.T) {
	now := time.Unix(1_700_000_100, 0)
	fake := &fakeContainers{
		refs: []ContainerRef{
			{ID: "ctr-expired", JobID: "job-a", Attempt: 1, Deadline: "1700000099"},
			{ID: "ctr-live", JobID: "job-b", Attempt: 1, Deadline: "1700000130"},
			{ID: "ctr-missing-label", JobID: "job-c", Attempt: 1},
			{ID: "ctr-invalid-label", JobID: "job-d", Attempt: 1, Deadline: "soon"},
			{ID: "ctr-gone", JobID: "job-e", Attempt: 1, Deadline: "1700000000"},
		},
		removeErrs: map[string]error{
			"ctr-gone": fmt.Errorf("remove container: %w", errdefs.ErrNotFound),
		},
	}

	removed, err := reapExpired(context.Background(), fake, now)
	if err != nil {
		t.Fatalf("reapExpired: %v", err)
	}
	wantRemoved := []string{"ctr-expired"}
	if !reflect.DeepEqual(fake.removed, wantRemoved) {
		t.Fatalf("removed = %v, want %v", fake.removed, wantRemoved)
	}
	if removed != 2 {
		t.Fatalf("reapExpired count = %d, want 2", removed)
	}
}

// TestReapExpiredRemoveErrorStops guards against a Docker failure aborting
// silently: a non-NotFound remove error is returned.
func TestReapExpiredRemoveErrorStops(t *testing.T) {
	now := time.Unix(1_700_000_100, 0)
	removeErr := errors.New("docker unavailable")
	fake := &fakeContainers{
		refs: []ContainerRef{
			{ID: "ctr-expired", JobID: "job-a", Attempt: 1, Deadline: "1700000099"},
		},
		removeErrs: map[string]error{"ctr-expired": removeErr},
	}

	removed, err := reapExpired(context.Background(), fake, now)
	if !errors.Is(err, removeErr) {
		t.Fatalf("reapExpired error = %v, want wrap of %v", err, removeErr)
	}
	if removed != 0 {
		t.Fatalf("reapExpired count = %d, want 0", removed)
	}
}
