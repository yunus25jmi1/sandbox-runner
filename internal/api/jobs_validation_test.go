package api_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// TestSubmitPostgresHostileStrings ensures NUL bytes and malformed env keys
// are rejected as 422 validation_failed before hashing or SQL, never 500.
func TestSubmitPostgresHostileStrings(t *testing.T) {
	tests := []struct {
		name      string
		body      string
		wantField string
	}{
		{
			name:      "NUL in argv element",
			body:      fmt.Sprintf(`{"image":%q,"argv":["ok","bad\u0000arg"]}`, imageAlpine),
			wantField: "argv",
		},
		{
			name:      "NUL in env key",
			body:      fmt.Sprintf(`{"image":%q,"env":{"BAD\u0000KEY":"v"}}`, imageAlpine),
			wantField: "env",
		},
		{
			name:      "NUL in env value",
			body:      fmt.Sprintf(`{"image":%q,"env":{"K":"bad\u0000value"}}`, imageAlpine),
			wantField: "env",
		},
		{
			name:      "NUL in stdin",
			body:      fmt.Sprintf(`{"image":%q,"stdin":"bad\u0000stdin"}`, imageAlpine),
			wantField: "stdin",
		},
		{
			name:      "empty env key",
			body:      fmt.Sprintf(`{"image":%q,"env":{"":"v"}}`, imageAlpine),
			wantField: "env",
		},
		{
			name:      "env key with equals",
			body:      fmt.Sprintf(`{"image":%q,"env":{"A=B":"v"}}`, imageAlpine),
			wantField: "env",
		},
		{
			name:      "env key with control character",
			body:      fmt.Sprintf(`{"image":%q,"env":{"A\u0001B":"v"}}`, imageAlpine),
			wantField: "env",
		},
		{
			name:      "env key with DEL",
			body:      fmt.Sprintf(`{"image":%q,"env":{"A\u007fB":"v"}}`, imageAlpine),
			wantField: "env",
		},
	}

	f := newFixture(t)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			idemKey := "hostile-" + strings.ReplaceAll(tc.name, " ", "-")
			rec := f.submit(t, idemKey, tc.body)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d, want 422 (never 500); body=%s", rec.Code, rec.Body.String())
			}
			env := decodeError(t, rec)
			if env.Error.Code != "validation_failed" {
				t.Errorf("code = %q, want validation_failed", env.Error.Code)
			}
			if !env.hasField(tc.wantField) {
				t.Errorf("details = %+v, want field %q", env.Error.Details, tc.wantField)
			}
			for _, detail := range env.Error.Details {
				if detail.Issue == "" {
					t.Errorf("detail %+v has empty issue", detail)
				}
			}
		})
	}
}

// TestSubmitEnvIssuesDeterministic verifies env details are produced in sorted
// key order even though env decodes into a map.
func TestSubmitEnvIssuesDeterministic(t *testing.T) {
	f := newFixture(t)
	body := fmt.Sprintf(`{"image":%q,"env":{"A":"bad\u0000value","Z=":"v"}}`, imageAlpine)

	var first []string
	for i := 0; i < 20; i++ {
		rec := f.submit(t, fmt.Sprintf("deterministic-%d", i), body)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("attempt %d status = %d, want 422; body=%s", i, rec.Code, rec.Body.String())
		}
		env := decodeError(t, rec)
		var issues []string
		for _, detail := range env.Error.Details {
			if detail.Field == "env" {
				issues = append(issues, detail.Issue)
			}
		}
		want := []string{
			"env values must not contain NUL bytes",
			"env keys must not contain '='",
		}
		if !slices.Equal(issues, want) {
			t.Fatalf("attempt %d env issues = %v, want %v", i, issues, want)
		}
		if i == 0 {
			first = issues
		} else if !slices.Equal(issues, first) {
			t.Fatalf("attempt %d env issues = %v, want stable %v", i, issues, first)
		}
	}
}

// TestSubmitValidSpecialEnvAndStdin confirms the new checks do not reject
// valid printable keys, values with control characters, or stdin.
func TestSubmitValidSpecialEnvAndStdin(t *testing.T) {
	f := newFixture(t)
	body := fmt.Sprintf(`{"image":%q,"argv":["sh","-c","true"],"env":{"FOO_BAR":"line1\nline2","EMPTY":""},"stdin":"plain"}`, imageAlpine)
	rec := f.submit(t, "valid-special-env", body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body=%s", rec.Code, rec.Body.String())
	}
}

// TestSubmitRejectsDuplicateJSONKeys rejects repeated keys at any nesting depth
// instead of letting encoding/json apply the last value silently.
func TestSubmitRejectsDuplicateJSONKeys(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		wantStatus int
	}{
		{
			name:       "duplicate top-level key",
			body:       fmt.Sprintf(`{"image":%q,"image":%q}`, imageAlpine, imageGit),
			wantStatus: http.StatusUnprocessableEntity,
		},
		{
			name:       "duplicate nested env key",
			body:       fmt.Sprintf(`{"image":%q,"env":{"K":"a","K":"b"}}`, imageAlpine),
			wantStatus: http.StatusUnprocessableEntity,
		},
		{
			name:       "distinct keys accepted",
			body:       fmt.Sprintf(`{"image":%q,"env":{"K1":"a","K2":"b"}}`, imageAlpine),
			wantStatus: http.StatusCreated,
		},
	}

	f := newFixture(t)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			idemKey := "dup-" + strings.ReplaceAll(tc.name, " ", "-")
			rec := f.submit(t, idemKey, tc.body)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantStatus != http.StatusUnprocessableEntity {
				return
			}
			env := decodeError(t, rec)
			if env.Error.Code != "validation_failed" {
				t.Errorf("code = %q, want validation_failed", env.Error.Code)
			}
			if !env.hasField("body") {
				t.Errorf("details = %+v, want field body", env.Error.Details)
			}
		})
	}
}
