package store

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Authenticate resolves a raw API key to its tenant. Unknown, empty, revoked,
// and malformed keys all return ErrUnauthorized.
func (s *Store) Authenticate(ctx context.Context, rawKey string) (Tenant, error) {
	if !validAPIKeyFormat(rawKey) {
		return Tenant{}, ErrUnauthorized
	}
	sum := sha256.Sum256([]byte(rawKey))
	var tenant Tenant
	err := s.pool.QueryRow(ctx, `
		select t.id::text, t.name
		from api_keys k
		join tenants t on t.id = k.tenant_id
		where k.key_hash = $1 and k.revoked_at is null`, sum[:]).Scan(&tenant.ID, &tenant.Name)
	if errors.Is(err, pgx.ErrNoRows) {
		return Tenant{}, ErrUnauthorized
	}
	if err != nil {
		return Tenant{}, fmt.Errorf("authenticate key: %w", err)
	}
	return tenant, nil
}

// validAPIKeyFormat enforces the spec's 16–128 printable ASCII key format
// before hashing, so malformed credentials are rejected at the edge of the
// lookup.
func validAPIKeyFormat(rawKey string) bool {
	if len(rawKey) < 16 || len(rawKey) > 128 {
		return false
	}
	for i := 0; i < len(rawKey); i++ {
		if rawKey[i] < 0x20 || rawKey[i] > 0x7e {
			return false
		}
	}
	return true
}
