package sandbox

import (
	"context"
	"fmt"
	"strconv"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"
)

// ContainerRef identifies a sandbox container by its labels. Deadline is the
// raw sandbox.deadline label (empty when the container has none).
type ContainerRef struct {
	ID       string
	JobID    string
	Attempt  int
	Deadline string
}

// containerLister is the subset of the Docker API Sweep needs.
type containerLister interface {
	ListContainers(ctx context.Context) ([]ContainerRef, error)
	RemoveContainer(ctx context.Context, id string) error
}

// NewClient returns a Docker client configured from the environment
// (DOCKER_HOST, DOCKER_TLS_VERIFY, DOCKER_CERT_PATH). API version negotiation
// is on by default.
func NewClient() (*client.Client, error) {
	return client.New(client.FromEnv)
}

// Sweep removes every sandbox container for which keep returns false. It is
// the only reaping primitive: callers decide which attempts are live and hand
// the predicate over. A keep or remove error stops the sweep and is returned so
// the worker can retry later rather than silently leaking containers.
func (r *Runner) Sweep(ctx context.Context, keep func(ContainerRef) (bool, error)) error {
	return sweep(ctx, dockerContainers{cli: r.cli}, keep)
}

func sweep(ctx context.Context, containers containerLister, keep func(ContainerRef) (bool, error)) error {
	refs, err := containers.ListContainers(ctx)
	if err != nil {
		return fmt.Errorf("list sandbox containers: %w", err)
	}
	for _, ref := range refs {
		alive, err := keep(ref)
		if err != nil {
			return fmt.Errorf("keep container %s: %w", ref.ID, err)
		}
		if alive {
			continue
		}
		if err := containers.RemoveContainer(ctx, ref.ID); err != nil {
			if isDockerNotFound(err) {
				// Another sweeper or Runner.Run's deferred removal won the race.
				continue
			}
			return fmt.Errorf("remove container %s: %w", ref.ID, err)
		}
	}
	return nil
}

type dockerContainers struct {
	cli *client.Client
}

// isDockerNotFound reports whether err is the Docker API's NotFound class.
func isDockerNotFound(err error) bool {
	return errdefs.IsNotFound(err)
}

func (d dockerContainers) ListContainers(ctx context.Context) ([]ContainerRef, error) {
	callCtx, cancel := dockerCallContext(ctx)
	defer cancel()
	listed, err := d.cli.ContainerList(callCtx, client.ContainerListOptions{
		All:     true,
		Filters: client.Filters{}.Add("label", labelApp+"="+appName),
	})
	if err != nil {
		return nil, err
	}

	refs := make([]ContainerRef, 0, len(listed.Items))
	for _, item := range listed.Items {
		attempt := -1 // safe sentinel: keep predicates reject a negative attempt
		if rawAttempt, ok := item.Labels[labelAttempt]; ok {
			parsed, err := strconv.Atoi(rawAttempt)
			if err == nil {
				attempt = parsed
			}
		}
		// A missing or unparseable attempt label must not abort the sweep: the
		// container is still listed with Attempt -1 so the keep predicate
		// rejects it and the sweep removes it.
		refs = append(refs, ContainerRef{
			ID:       item.ID,
			JobID:    item.Labels[labelJobID],
			Attempt:  attempt,
			Deadline: item.Labels[labelDeadline],
		})
	}
	return refs, nil
}

func (d dockerContainers) RemoveContainer(ctx context.Context, id string) error {
	callCtx, cancel := dockerCallContext(ctx)
	defer cancel()
	if _, err := d.cli.ContainerRemove(callCtx, id, client.ContainerRemoveOptions{Force: true}); err != nil {
		return err
	}
	return nil
}
