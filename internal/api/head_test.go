package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestHeadOnGetRoutes checks HEAD reuses the GET handler, strips the body,
// keeps auth enforcement, and leaves POST-only routes at 405.
func TestHeadOnGetRoutes(t *testing.T) {
	f := newFixture(t)

	submit := f.submit(t, "head-job", fmt.Sprintf(`{"image":%q}`, imageAlpine))
	if submit.Code != http.StatusCreated {
		t.Fatalf("submit status = %d, want 201; body=%s", submit.Code, submit.Body.String())
	}
	var job struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(submit.Body.Bytes(), &job); err != nil || job.ID == "" {
		t.Fatalf("decode job id: %v; body=%s", err, submit.Body.String())
	}

	head := func(path, auth string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodHead, path, nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		f.handler.ServeHTTP(rec, req)
		return rec
	}

	t.Run("healthz is 200 with no body", func(t *testing.T) {
		rec := head("/healthz", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if rec.Body.Len() != 0 {
			t.Errorf("body = %q, want empty", rec.Body.String())
		}
	})

	t.Run("get job is 200 with no body", func(t *testing.T) {
		rec := head("/v1/jobs/"+job.ID, "Bearer "+f.apiKey)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if rec.Body.Len() != 0 {
			t.Errorf("body = %q, want empty", rec.Body.String())
		}
	})

	t.Run("get job logs keeps GET status with no body", func(t *testing.T) {
		get := f.get(t, "/v1/jobs/"+job.ID+"/logs")
		rec := head("/v1/jobs/"+job.ID+"/logs", "Bearer "+f.apiKey)
		if rec.Code != get.Code {
			t.Fatalf("HEAD status = %d, want GET status %d", rec.Code, get.Code)
		}
		if rec.Body.Len() != 0 {
			t.Errorf("body = %q, want empty", rec.Body.String())
		}
	})

	t.Run("auth still required", func(t *testing.T) {
		rec := head("/v1/jobs/"+job.ID, "")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
		if rec.Body.Len() != 0 {
			t.Errorf("body = %q, want empty", rec.Body.String())
		}
	})

	t.Run("post-only route stays 405", func(t *testing.T) {
		rec := head("/v1/jobs", "Bearer "+f.apiKey)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d, want 405; body=%s", rec.Code, rec.Body.String())
		}
		if rec.Body.Len() != 0 {
			t.Errorf("body = %q, want empty", rec.Body.String())
		}
	})
}
