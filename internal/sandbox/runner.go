package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

const (
	// cleanupTimeout bounds kill, inspect, and remove after the run context
	// has already expired, so cleanup can never hang on a wedged daemon.
	cleanupTimeout = 10 * time.Second
	// dockerCallTimeout bounds any individual Docker API call whose caller did
	// not already supply a tighter deadline (image inspect and sweep calls).
	dockerCallTimeout = 10 * time.Second
	// maxRunTimeout matches the API's maximum timeout_seconds so a Spec with a
	// non-positive Timeout still cannot make create/attach/start/wait unbounded.
	maxRunTimeout = time.Hour
	// drainTimeout bounds how long Run waits for the attach stream to reach
	// EOF after the container is gone.
	drainTimeout = 5 * time.Second
)

// Runner creates, executes, inspects, and removes sandbox containers. It never
// pulls: the image must already be present on the daemon.
type Runner struct {
	cli     *client.Client
	runtime string
}

// NewRunner binds the Docker client and the runtime every job container must
// use. There is no default and no fallback: the caller names the runtime.
func NewRunner(cli *client.Client, runtime string) *Runner {
	return &Runner{cli: cli, runtime: runtime}
}

// cleanupContext detaches from the parent's cancellation so cleanup calls still
// run after ctx has expired, and bounds them with a fresh deadline.
func cleanupContext(parent context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(parent), cleanupTimeout)
}

// dockerCallContext bounds one Docker API call while still honoring any
// earlier deadline already carried by parent.
func dockerCallContext(parent context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(parent, dockerCallTimeout)
}

// drainWait consumes a ContainerWait delivery that the select below abandoned.
// ContainerWait sends on an unbuffered Result channel, so without a receiver
// its client goroutine would stay parked and never close the HTTP response.
func drainWait(wait client.ContainerWaitResult) {
	go func() {
		select {
		case <-wait.Result:
		case <-wait.Error:
		}
	}()
}

// drainCutoff reports whether err is the expected truncation or close produced
// by cutting off the attach stream at drainTimeout.
func drainCutoff(err error) bool {
	return errors.Is(err, net.ErrClosed) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

// Run executes spec and returns its result. The container is removed before
// Run returns on every path, including create/start/attach failures.
func (r *Runner) Run(ctx context.Context, spec Spec) (result Result, runErr error) {
	stages := map[string]time.Duration{}
	result.Stages = stages
	last := time.Now()
	lap := func(name string) {
		now := time.Now()
		stages[name] = now.Sub(last)
		last = now
	}

	// Never pull: a missing image is a sandbox_error for this attempt.
	imageCtx, cancelImageInspect := dockerCallContext(ctx)
	_, err := r.cli.ImageInspect(imageCtx, spec.Image)
	cancelImageInspect()
	lap("image_inspect")
	if err != nil {
		runErr = fmt.Errorf("inspect image %q: %w", spec.Image, err)
		result.Err = runErr
		return result, runErr
	}

	createdAt := time.Now()
	cfg, hostCfg := config(spec, r.runtime, createdAt)

	runCtx, cancel := context.WithTimeout(ctx, effectiveTimeout(spec))
	defer cancel()

	created, err := r.cli.ContainerCreate(runCtx, client.ContainerCreateOptions{
		Config:     &cfg,
		HostConfig: &hostCfg,
	})
	lap("create")
	if err != nil {
		runErr = fmt.Errorf("create container: %w", err)
		result.Err = runErr
		return result, runErr
	}
	containerID := created.ID

	// The container exists from here on, so removal runs on every path.
	defer func() {
		cleanupCtx, cancel := cleanupContext(ctx)
		defer cancel()
		if _, err := r.cli.ContainerRemove(cleanupCtx, containerID, client.ContainerRemoveOptions{Force: true}); err != nil && !isDockerNotFound(err) {
			removeErr := fmt.Errorf("remove container %s: %w", containerID, err)
			result.Err = errors.Join(result.Err, removeErr)
			runErr = errors.Join(runErr, removeErr)
		}
		lap("remove")
	}()

	// Attach before start so no output is missed and stdin is available to
	// the process from its first read.
	attach, err := r.cli.ContainerAttach(runCtx, containerID, client.ContainerAttachOptions{
		Stream: true,
		Stdin:  true,
		Stdout: true,
		Stderr: true,
	})
	lap("attach")
	if err != nil {
		runErr = fmt.Errorf("attach container %s: %w", containerID, err)
		result.Err = runErr
		return result, runErr
	}
	defer attach.Close()

	capture := newLogCapture()
	demuxDone := make(chan error, 1)
	go func() { demuxDone <- demux(attach.Reader, capture, capture) }()

	stdinDone := make(chan struct{})
	go func() {
		defer close(stdinDone)
		if len(spec.Stdin) > 0 {
			if _, err := attach.Conn.Write(spec.Stdin); err != nil {
				return
			}
		}
		_ = attach.CloseWrite()
	}()

	if _, err := r.cli.ContainerStart(runCtx, containerID, client.ContainerStartOptions{}); err != nil {
		lap("start")
		runErr = fmt.Errorf("start container %s: %w", containerID, err)
		result.Err = runErr
		attach.Close() // unblocks the demux reader; the deferred Close is a no-op
		<-demuxDone
		<-stdinDone
		return result, runErr
	}
	lap("start")

	wait := r.cli.ContainerWait(runCtx, containerID, client.ContainerWaitOptions{
		Condition: container.WaitConditionNotRunning,
	})

	stoppedByContext := false
	select {
	case exit := <-wait.Result:
		result.ExitCode = int(exit.StatusCode)
		if exit.Error != nil {
			runErr = fmt.Errorf("wait container %s: %s", containerID, exit.Error.Message)
		}
	case err := <-wait.Error:
		if errors.Is(err, context.DeadlineExceeded) {
			result.TimedOut = true
		} else {
			runErr = fmt.Errorf("wait container %s: %w", containerID, err)
		}
	case <-runCtx.Done():
		stoppedByContext = true
		drainWait(wait)
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			result.TimedOut = true
		} else {
			runErr = fmt.Errorf("run container %s: %w", containerID, runCtx.Err())
		}
	}
	lap("wait")

	if stoppedByContext || result.TimedOut || runErr != nil {
		killCtx, cancelKill := cleanupContext(ctx)
		_, _ = r.cli.ContainerKill(killCtx, containerID, client.ContainerKillOptions{Signal: "SIGKILL"})
		cancelKill()

		// Let the daemon settle the exit status before inspecting. Bounded by
		// a fresh context because runCtx may already be dead.
		stopCtx, cancelStop := cleanupContext(ctx)
		exit := r.cli.ContainerWait(stopCtx, containerID, client.ContainerWaitOptions{
			Condition: container.WaitConditionNotRunning,
		})
		select {
		case settled := <-exit.Result:
			result.ExitCode = int(settled.StatusCode)
		case <-exit.Error:
		case <-stopCtx.Done():
			drainWait(exit)
		}
		cancelStop()
	}
	lap("stop")

	inspectCtx, cancelInspect := cleanupContext(ctx)
	inspected, inspectErr := r.cli.ContainerInspect(inspectCtx, containerID, client.ContainerInspectOptions{})
	cancelInspect()
	if inspectErr != nil {
		runErr = errors.Join(runErr, fmt.Errorf("inspect container %s: %w", containerID, inspectErr))
	} else if state := inspected.Container.State; state != nil {
		result.OOMKilled = state.OOMKilled
		if stoppedByContext {
			result.ExitCode = state.ExitCode
		}
	}
	lap("inspect")

	// Collect output, then stop the stdin writer. Closing the attach stream is
	// the only way to unblock either side if the daemon keeps it open.
	drainTimer := time.NewTimer(drainTimeout)
	defer drainTimer.Stop()
	select {
	case err := <-demuxDone:
		if err != nil && !errors.Is(err, net.ErrClosed) {
			runErr = errors.Join(runErr, fmt.Errorf("demux container %s output: %w", containerID, err))
		}
	case <-drainTimer.C:
		attach.Close()
		if err := <-demuxDone; err != nil && !drainCutoff(err) {
			runErr = errors.Join(runErr, fmt.Errorf("demux container %s output: %w", containerID, err))
		}
	}
	lap("drain")

	stdinTimer := time.NewTimer(drainTimeout)
	defer stdinTimer.Stop()
	select {
	case <-stdinDone:
	case <-stdinTimer.C:
		// A daemon that keeps the hijacked connection open would otherwise
		// block Run here forever; closing it unblocks the pending write.
		attach.Close()
		<-stdinDone
	}
	lap("stdin")

	result.Log = capture.Result()
	if runErr != nil {
		result.Err = errors.Join(result.Err, runErr)
	}
	return result, runErr
}
