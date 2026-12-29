package sandbox

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/moby/moby/client"
)

// RequireRuntime confirms the Docker daemon has the named runtime registered.
// The worker calls it before its first claim so a daemon without the runtime
// stops startup instead of creating containers under another runtime.
func RequireRuntime(ctx context.Context, cli *client.Client, name string) error {
	if name == "" {
		return errors.New("sandbox runtime name is required")
	}

	callCtx, cancel := dockerCallContext(ctx)
	defer cancel()
	info, err := cli.Info(callCtx, client.InfoOptions{})
	if err != nil {
		return fmt.Errorf("inspect docker info: %w", err)
	}
	if _, ok := info.Info.Runtimes[name]; ok {
		return nil
	}

	available := make([]string, 0, len(info.Info.Runtimes))
	for runtimeName := range info.Info.Runtimes {
		available = append(available, runtimeName)
	}
	sort.Strings(available)
	list := "none"
	if len(available) > 0 {
		list = strings.Join(available, ", ")
	}
	return fmt.Errorf("docker runtime %q is not registered (available: %s)", name, list)
}
