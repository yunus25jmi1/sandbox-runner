package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

// jobIDParam extracts the {id} path value and requires a canonical UUID. A
// malformed ID is answered with 404 not_found here, so it never reaches the
// store (and never becomes a Postgres uuid-cast error).
func jobIDParam(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := chi.URLParam(r, "id")
	if !validUUID(id) {
		writeNotFound(w, "job not found")
		return "", false
	}
	return id, true
}

// validUUID reports whether s is a canonical 8-4-4-4-12 hexadecimal UUID. It
// mirrors store's internal check; duplicating the pure predicate keeps the
// store package's exported surface unchanged.
func validUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F') {
				return false
			}
		}
	}
	return true
}
