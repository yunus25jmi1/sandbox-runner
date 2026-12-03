package sandbox

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

type fakeContainers struct {
	refs    []ContainerRef
	removed []string
	keepErr error
}

func (f *fakeContainers) ListContainers(context.Context) ([]ContainerRef, error) {
	return f.refs, nil
}

func (f *fakeContainers) RemoveContainer(_ context.Context, id string) error {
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
