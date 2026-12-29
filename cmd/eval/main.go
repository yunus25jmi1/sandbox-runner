// Command eval reads a trajectory file and either prints a redacted job body
// (dry-run) or submits it to the sandbox-runner API.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
)

const (
	defaultAPIURL   = "http://localhost:8080"
	submitTimeout   = 30 * time.Second
	maxResponseBody = 1 << 20
)

type trajectory struct {
	Image          string            `json:"image"`
	Argv           []string          `json:"argv"`
	Env            map[string]string `json:"env"`
	TimeoutSeconds *int              `json:"timeout_seconds,omitempty"`
	CPUMillis      *int              `json:"cpu_millis,omitempty"`
	MemoryMB       *int              `json:"memory_mb,omitempty"`
	PIDsLimit      *int              `json:"pids_limit,omitempty"`
	MaxAttempts    *int              `json:"max_attempts,omitempty"`
}

// previewBody is the dry-run view of a job: env values are never rendered.
type previewBody struct {
	Image          string   `json:"image"`
	Argv           []string `json:"argv"`
	EnvKeys        []string `json:"env_keys"`
	TimeoutSeconds *int     `json:"timeout_seconds,omitempty"`
	CPUMillis      *int     `json:"cpu_millis,omitempty"`
	MemoryMB       *int     `json:"memory_mb,omitempty"`
	PIDsLimit      *int     `json:"pids_limit,omitempty"`
	MaxAttempts    *int     `json:"max_attempts,omitempty"`
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "eval:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("eval", flag.ContinueOnError)
	trajectoryPath := flags.String("trajectory", "", "path to a trajectory JSON file")
	dryRun := flags.Bool("dry-run", false, "print the redacted job body without submitting")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *trajectoryPath == "" {
		return errors.New("-trajectory is required")
	}

	job, err := loadTrajectory(*trajectoryPath)
	if err != nil {
		return err
	}

	if *dryRun {
		return writePreview(stdout, job)
	}
	return submit(job, stdout)
}

func loadTrajectory(path string) (trajectory, error) {
	file, err := os.Open(path)
	if err != nil {
		return trajectory{}, fmt.Errorf("open trajectory: %w", err)
	}
	defer file.Close()

	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	var job trajectory
	if err := decoder.Decode(&job); err != nil {
		return trajectory{}, fmt.Errorf("decode trajectory: %w", err)
	}
	if job.Image == "" {
		return trajectory{}, errors.New("trajectory: image is required")
	}
	if job.Argv == nil {
		job.Argv = []string{}
	}
	if job.Env == nil {
		job.Env = map[string]string{}
	}
	return job, nil
}

func writePreview(w io.Writer, job trajectory) error {
	keys := make([]string, 0, len(job.Env))
	for key := range job.Env {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	preview := previewBody{
		Image:          job.Image,
		Argv:           job.Argv,
		EnvKeys:        keys,
		TimeoutSeconds: job.TimeoutSeconds,
		CPUMillis:      job.CPUMillis,
		MemoryMB:       job.MemoryMB,
		PIDsLimit:      job.PIDsLimit,
		MaxAttempts:    job.MaxAttempts,
	}
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(preview); err != nil {
		return fmt.Errorf("write dry-run body: %w", err)
	}
	return nil
}

func submit(job trajectory, w io.Writer) error {
	apiURL := strings.TrimRight(os.Getenv("SANDBOX_API_URL"), "/")
	if apiURL == "" {
		apiURL = defaultAPIURL
	}
	apiKey := os.Getenv("SANDBOX_API_KEY")
	if apiKey == "" {
		return errors.New("SANDBOX_API_KEY is required")
	}

	key, err := newIdempotencyKey()
	if err != nil {
		return err
	}

	body, err := json.Marshal(job)
	if err != nil {
		return fmt.Errorf("encode job body: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), submitTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL+"/v1/jobs", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("submit job: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody))
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("submit job: status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	if _, err := w.Write(append(respBody, '\n')); err != nil {
		return fmt.Errorf("write response: %w", err)
	}
	return nil
}

func newIdempotencyKey() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate idempotency key: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}
