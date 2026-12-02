package api

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// health answers liveness for the load balancer. It performs a bounded Ping so
// a dead database is reported as unavailable rather than as a false healthy.
func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	status := http.StatusOK
	body := map[string]string{"status": "ok"}
	if err := s.store.Ping(ctx); err != nil {
		s.logger().Warn("health ping failed", "error", err)
		status = http.StatusServiceUnavailable
		body = map[string]string{"status": "unavailable"}
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
