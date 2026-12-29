package sandbox

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/moby/moby/client"
)

// ReapExpired removes every sandbox container whose sandbox.deadline label has
// passed. It is the host-local backstop for a dead worker: the worker's own
// timeout only runs while the process is alive, and no peer host can reach this
// Docker daemon. Containers without a valid deadline label are ignored, and a
// NotFound on remove counts as success because another sweeper may have won the
// race. It returns the number of containers removed or already gone.
func ReapExpired(ctx context.Context, cli *client.Client, now time.Time) (int, error) {
	return reapExpired(ctx, dockerContainers{cli: cli}, now)
}

func reapExpired(ctx context.Context, containers containerLister, now time.Time) (int, error) {
	refs, err := containers.ListContainers(ctx)
	if err != nil {
		return 0, fmt.Errorf("list sandbox containers: %w", err)
	}
	removed := 0
	for _, ref := range refs {
		if !deadlineExpired(ref, now) {
			continue
		}
		if err := containers.RemoveContainer(ctx, ref.ID); err != nil {
			if isDockerNotFound(err) {
				removed++
				continue
			}
			return removed, fmt.Errorf("remove container %s: %w", ref.ID, err)
		}
		removed++
	}
	return removed, nil
}

// deadlineExpired reports whether ref carries a valid sandbox.deadline label
// at or before now. A missing, non-numeric, or non-positive label is never
// expired: the reaper only acts on containers that declare a deadline.
func deadlineExpired(ref ContainerRef, now time.Time) bool {
	epoch, err := strconv.ParseInt(ref.Deadline, 10, 64)
	if err != nil || epoch <= 0 {
		return false
	}
	return !now.Before(time.Unix(epoch, 0))
}
