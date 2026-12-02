package store

import "time"

// Tenant is an authenticated API tenant.
type Tenant struct {
	ID   string
	Name string
}

// Job is the API-visible view of a job. Secret-bearing fields (env values and
// stdin contents) are never populated here.
type Job struct {
	ID             string
	TenantID       string
	Status         string
	Image          string
	Argv           []string
	EnvKeys        []string
	HasStdin       bool
	TimeoutSeconds int
	CPUMillis      int
	MemoryMB       int
	PIDsLimit      int
	Attempts       int
	MaxAttempts    int
	ExitCode       *int
	FailureReason  *string
	LogObjectKey   *string
	LogBytes       *int64
	LogTruncated   bool
	CreatedAt      time.Time
	StartedAt      *time.Time
	FinishedAt     *time.Time
	LeaseExpiresAt *time.Time
}

// ClaimedJob is the worker-only view of a job. It carries the values needed to
// run the container and must never be serialized to an API response.
type ClaimedJob struct {
	Job
	Env   map[string]string
	Stdin []byte
}
