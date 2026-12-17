package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"sandbox-runner/internal/ids"
)

// jobIDParam extracts the {id} path value and requires a canonical UUID. A
// malformed ID is answered with 404 not_found here, so it never reaches the
// store (and never becomes a Postgres uuid-cast error).
func jobIDParam(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := chi.URLParam(r, "id")
	if !ids.ValidUUID(id) {
		writeNotFound(w, "job not found")
		return "", false
	}
	return id, true
}
