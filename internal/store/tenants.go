package store

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Authenticate resolves a raw API key to its tenant. Unknown, empty, and
// revoked keys all return ErrUnauthorized.
func (s *Store) Authenticate(ctx context.Context, rawKey string) (Tenant, error) {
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
