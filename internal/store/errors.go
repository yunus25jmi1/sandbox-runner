package store

import "errors"

var (
	// ErrNotFound is returned when a job is absent or owned by another tenant.
	ErrNotFound = errors.New("job not found")
	// ErrIdempotencyConflict is returned when a key is reused with a different
	// payload hash.
	ErrIdempotencyConflict = errors.New("idempotency key reused with a different payload")
	// ErrUnauthorized is returned when a key is missing, unknown, or revoked.
	ErrUnauthorized = errors.New("unauthorized")
)
