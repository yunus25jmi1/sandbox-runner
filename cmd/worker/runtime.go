//go:build !integration

package main

// sandboxRuntime is the Docker runtime every job container requests. The
// worker has no env knob and never falls back to another runtime.
const sandboxRuntime = "runsc"
