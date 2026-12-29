package api

import (
	"encoding/json"
	"net/http"
)

// Stable error codes from docs/spec.md §8. v1 has no 400: malformed requests
// are 413, 415, or 422.
const (
	codeUnauthorized         = "unauthorized"
	codeRateLimited          = "rate_limited"
	codeNotFound             = "not_found"
	codeMethodNotAllowed     = "method_not_allowed"
	codeRequestTooLarge      = "request_too_large"
	codeUnsupportedMediaType = "unsupported_media_type"
	codeValidationFailed     = "validation_failed"
	codeIdempotencyConflict  = "idempotency_conflict"
	codeLogsNotReady         = "logs_not_ready"
	codeInternal             = "internal"
)

// fieldDetail names one validation issue without echoing request payloads.
type fieldDetail struct {
	Field string `json:"field"`
	Issue string `json:"issue"`
}

type errorEnvelope struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code    string        `json:"code"`
	Message string        `json:"message"`
	Details []fieldDetail `json:"details"`
}

// writeError writes the spec error envelope. details is always an array so
// clients can rely on the shape.
func writeError(w http.ResponseWriter, status int, code, message string, details ...fieldDetail) {
	if details == nil {
		details = []fieldDetail{}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(errorEnvelope{
		Error: errorBody{Code: code, Message: message, Details: details},
	})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeValidationError(w http.ResponseWriter, details []fieldDetail) {
	writeError(w, http.StatusUnprocessableEntity, codeValidationFailed,
		"request validation failed", details...)
}

func writeNotFound(w http.ResponseWriter, message string) {
	writeError(w, http.StatusNotFound, codeNotFound, message)
}

func writeInternal(w http.ResponseWriter) {
	writeError(w, http.StatusInternalServerError, codeInternal, "internal server error")
}
