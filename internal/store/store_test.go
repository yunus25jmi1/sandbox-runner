package store_test

import (
	"context"
	"strings"
	"testing"

	"sandbox-runner/internal/store"
)

func TestOpenParseErrorDoesNotLeakPassword(t *testing.T) {
	tests := []struct {
		name   string
		dsn    string
		secret string
	}{
		{
			name:   "url with invalid port",
			dsn:    "postgres://user:topsecret@host:notaport/db",
			secret: "topsecret",
		},
		{
			name:   "url with space in password",
			dsn:    "postgres://user:pa ss@host/db",
			secret: "pa ss",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := store.Open(context.Background(), tt.dsn)
			if err == nil {
				t.Fatalf("Open(%q) succeeded, want a parse error", tt.dsn)
			}
			if strings.Contains(err.Error(), tt.secret) {
				t.Fatalf("Open() error leaked the password: %v", err)
			}
			if !strings.Contains(err.Error(), "invalid DATABASE_URL") {
				t.Fatalf("Open() error = %v, want the static invalid DATABASE_URL message", err)
			}
		})
	}
}
