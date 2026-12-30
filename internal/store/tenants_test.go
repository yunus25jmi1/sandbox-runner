package store_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"sandbox-runner/internal/store"
	"sandbox-runner/internal/testutil"
)

func TestAuthenticate(t *testing.T) {
	st := testutil.NewDB(t)
	ctx := context.Background()

	activeTenant := testutil.SeedTenant(t)
	activeKey := "active-key-" + activeTenant
	testutil.SeedAPIKey(t, activeTenant, activeKey)

	revokedTenant := testutil.SeedTenant(t)
	revokedKey := "revoked-key-" + revokedTenant
	testutil.SeedAPIKey(t, revokedTenant, revokedKey)
	testutil.RevokeAPIKey(t, revokedKey)

	shortTenant := testutil.SeedTenant(t)
	testutil.SeedAPIKey(t, shortTenant, "short-key")
	controlTenant := testutil.SeedTenant(t)
	controlKey := "control\x01key-" + controlTenant
	testutil.SeedAPIKey(t, controlTenant, controlKey)

	tests := []struct {
		name       string
		key        string
		wantTenant string
		wantErr    error
	}{
		{name: "active key", key: activeKey, wantTenant: activeTenant},
		{name: "unknown key", key: "unknown-key", wantErr: store.ErrUnauthorized},
		{name: "revoked key", key: revokedKey, wantErr: store.ErrUnauthorized},
		{name: "empty key", key: "", wantErr: store.ErrUnauthorized},
		{name: "seeded short key rejected", key: "short-key", wantErr: store.ErrUnauthorized},
		{name: "seeded control-character key rejected", key: controlKey, wantErr: store.ErrUnauthorized},
		{name: "non-ASCII key rejected", key: strings.Repeat("k", 20) + "\u00e9", wantErr: store.ErrUnauthorized},
		{name: "overlong key rejected", key: strings.Repeat("k", 129), wantErr: store.ErrUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tenant, err := st.Authenticate(ctx, tt.key)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Authenticate() error = %v, want %v", err, tt.wantErr)
			}
			if tenant.ID != tt.wantTenant {
				t.Fatalf("Authenticate() tenant = %q, want %q", tenant.ID, tt.wantTenant)
			}
			if tt.wantErr == nil && tenant.Name == "" {
				t.Fatal("Authenticate() returned an empty tenant name")
			}
		})
	}
}
