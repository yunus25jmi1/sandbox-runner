package sandbox

import (
	"strconv"
	"time"

	"github.com/moby/moby/api/types/container"
)

const (
	labelApp      = "app"
	labelJobID    = "sandbox.job_id"
	labelAttempt  = "sandbox.attempt"
	labelDeadline = "sandbox.deadline"

	appName     = "sandbox-runner"
	sandboxUser = "65534:65534"

	tmpfsMount = "/tmp"
	tmpfsOpts  = "rw,noexec,nosuid,size=64m"

	// deadlineGrace lets Worker.Run time out and clean up the container before
	// the host-side reaper treats it as orphaned.
	deadlineGrace = 30 * time.Second
)

// Spec is one job attempt to execute in a sandboxed container.
type Spec struct {
	Image     string
	Argv      []string
	Env       []string
	Stdin     []byte
	Timeout   time.Duration
	CPUMillis int
	MemoryMB  int
	PIDsLimit int
	JobID     string
	Attempt   int
}

// effectiveTimeout is the wall-clock bound Run enforces for spec. A non-positive
// Timeout falls back to the API's maximum so no container can run unbounded.
func effectiveTimeout(spec Spec) time.Duration {
	if spec.Timeout <= 0 {
		return maxRunTimeout
	}
	return spec.Timeout
}

// config builds the container configuration and host configuration for spec
// under the named Docker runtime at creation time now. It is pure so the
// isolation contract can be asserted without a Docker daemon. Every control in
// docs/spec.md §9 is set here, including the labels Sweep and the deadline
// reaper rely on.
func config(spec Spec, runtime string, now time.Time) (container.Config, container.HostConfig) {
	initProcess := true
	pidsLimit := int64(spec.PIDsLimit)
	memoryBytes := int64(spec.MemoryMB) * (1 << 20)
	deadline := now.Add(effectiveTimeout(spec) + deadlineGrace).Unix()

	cfg := container.Config{
		Image:        spec.Image,
		Cmd:          spec.Argv,
		Env:          spec.Env,
		User:         sandboxUser,
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
		OpenStdin:    true,
		StdinOnce:    true,
		Tty:          false,
		Labels: map[string]string{
			labelApp:      appName,
			labelJobID:    spec.JobID,
			labelAttempt:  strconv.Itoa(spec.Attempt),
			labelDeadline: strconv.FormatInt(deadline, 10),
		},
	}

	hostCfg := container.HostConfig{
		Runtime:        runtime,
		NetworkMode:    "none",
		ReadonlyRootfs: true,
		CapDrop:        []string{"ALL"},
		SecurityOpt:    []string{"no-new-privileges:true"},
		AutoRemove:     false,
		Init:           &initProcess,
		Tmpfs:          map[string]string{tmpfsMount: tmpfsOpts},
		LogConfig:      container.LogConfig{Type: "none"},
		Resources: container.Resources{
			Memory:     memoryBytes,
			MemorySwap: memoryBytes,
			NanoCPUs:   int64(spec.CPUMillis) * 1_000_000,
			PidsLimit:  &pidsLimit,
		},
	}

	return cfg, hostCfg
}
