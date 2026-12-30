package sandbox

import "time"

// Failure reasons from docs/spec.md §13.
const (
	FailureTimedOut     = "timed_out"
	FailureOOMKilled    = "oom_killed"
	FailureNonzeroExit  = "nonzero_exit"
	FailureSandboxError = "sandbox_error"
)

// Result is the outcome of one sandboxed run. Err records a Docker/API failure
// so FailureReason can report it even when the container exited 0 (for example
// when inspection or removal failed).
type Result struct {
	ExitCode  int
	OOMKilled bool
	TimedOut  bool
	Log       LogResult
	Err       error
	// Stages records wall-clock time spent in each phase of Run, keyed by
	// stage name. Diagnostic only: nothing in the outcome depends on it.
	Stages map[string]time.Duration
}

// FailureReason maps the result to the failure_reason stored by the worker,
// using the precedence from docs/spec.md §9: timeout, then OOM kill, then a
// non-zero exit, then a Docker error. A clean exit returns nil.
func (r Result) FailureReason() *string {
	var reason string
	switch {
	case r.TimedOut:
		reason = FailureTimedOut
	case r.OOMKilled:
		reason = FailureOOMKilled
	case r.ExitCode != 0:
		reason = FailureNonzeroExit
	case r.Err != nil:
		reason = FailureSandboxError
	default:
		return nil
	}
	return &reason
}
