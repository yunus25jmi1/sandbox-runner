//go:build integration

package main

// Integration proofs run on a local Docker daemon without gVisor, so the
// integration build constructs the runner with runc explicitly.
const sandboxRuntime = "runc"
