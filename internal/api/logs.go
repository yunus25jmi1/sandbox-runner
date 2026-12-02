package api

import (
	"errors"
	"net/http"

	"sandbox-runner/internal/store"
)

// getJobLogs is the M1 stub. A job that has not produced a log object answers
// 409 logs_not_ready; unknown, foreign, and malformed IDs answer 404.
// M2-T3 replaces the body of this handler with a presigned URL.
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
	if job.LogObjectKey == nil {
		writeError(w, http.StatusConflict, codeLogsNotReady,
			"logs are not ready for this job")
		return
	}
	// Log presigning arrives with objstore in M2-T3; no M1 worker writes a log
	// object, so this branch is unreachable in the current milestone.
	writeError(w, http.StatusConflict, codeLogsNotReady,
		"logs are not ready for this job")
}
