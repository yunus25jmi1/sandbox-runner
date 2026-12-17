package api

import (
	"errors"
	"net/http"

	"sandbox-runner/internal/store"
)

// getJobLogs redirects to a presigned object-store URL when log storage and a
// log object are both present. A job without logs (or an API without a
// configured presigner) answers 409 logs_not_ready; unknown, foreign, and
// malformed IDs answer 404.
func (s *Server) getJobLogs(w http.ResponseWriter, r *http.Request) {
	tenant, ok := tenantFrom(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, codeUnauthorized, "missing bearer token")
		return
	}
	id, ok := jobIDParam(w, r)
	if !ok {
		return
	}
	job, err := s.store.GetJob(r.Context(), tenant.ID, id)
	if errors.Is(err, store.ErrNotFound) {
		writeNotFound(w, "job not found")
		return
	}
	if err != nil {
		s.logger().Error("get job logs", "error", err)
		writeInternal(w)
		return
	}
	if job.LogObjectKey == nil || s.logPresigner == nil {
		writeError(w, http.StatusConflict, codeLogsNotReady,
			"logs are not ready for this job")
		return
	}
	location, err := s.logPresigner.PresignGet(r.Context(), *job.LogObjectKey, s.logPresignTTL)
	if err != nil {
		s.logger().Error("presign job logs", "job_id", job.ID, "error", err)
		writeInternal(w)
		return
	}
	if location == "" {
		s.logger().Error("presign job logs returned an empty URL", "job_id", job.ID)
		writeInternal(w)
		return
	}
	w.Header().Set("Location", location)
	w.WriteHeader(http.StatusFound)
}
