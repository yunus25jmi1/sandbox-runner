package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"sandbox-runner/internal/store"
)

const (
	maxBodyBytes   = 128 << 10
	maxIdemKeySize = 128

	maxArgvElements = 64
	maxArgvBytes    = 64 << 10
	maxEnvKeys      = 64
	maxEnvBytes     = 64 << 10
	maxStdinBytes   = 64 << 10

	defaultTimeoutSeconds = 300
	defaultCPUMillis      = 500
	defaultMemoryMB       = 512
	defaultPIDsLimit      = 128
	defaultMaxAttempts    = 2
)

var (
	digestRE        = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
	repoComponentRE = regexp.MustCompile(`^[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*$`)
	registryRE      = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)*(?::[0-9]+)?$`)
	// tagRE matches the Docker tag grammar. The tag is part of the stored
	// image_ref, so it must not carry whitespace, '@', or NUL bytes that the
	// jobs_image_digest check rejects.
	tagRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
)

// optionalInt distinguishes an omitted field from an explicit JSON null or
// value. Null is rejected during validation instead of silently applying the
// field default.
type optionalInt struct {
	Set   bool
	Null  bool
	Value int
}

func (o *optionalInt) UnmarshalJSON(data []byte) error {
	o.Set = true
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		o.Null = true
		return nil
	}
	return json.Unmarshal(trimmed, &o.Value)
}

// submitRequest keeps argv/env/stdin as raw JSON so JSON null cannot silently
// become an empty string: argv elements and env values must be strings, and
// stdin is the only nullable field. argv/env treat omitted and []/{} identically
// after normalization.
type submitRequest struct {
	Image          string          `json:"image"`
	Argv           json.RawMessage `json:"argv"`
	Env            json.RawMessage `json:"env"`
	Stdin          json.RawMessage `json:"stdin"`
	TimeoutSeconds optionalInt     `json:"timeout_seconds"`
	CPUMillis      optionalInt     `json:"cpu_millis"`
	MemoryMB       optionalInt     `json:"memory_mb"`
	PIDsLimit      optionalInt     `json:"pids_limit"`
	MaxAttempts    optionalInt     `json:"max_attempts"`
}

// canonicalSpec is the normalized spec that payload_hash covers. encoding/json
// sorts map keys, so env spelling order cannot change the hash.
type canonicalSpec struct {
	Image          string            `json:"image"`
	Argv           []string          `json:"argv"`
	Env            map[string]string `json:"env"`
	Stdin          *string           `json:"stdin"`
	TimeoutSeconds int               `json:"timeout_seconds"`
	CPUMillis      int               `json:"cpu_millis"`
	MemoryMB       int               `json:"memory_mb"`
	PIDsLimit      int               `json:"pids_limit"`
	MaxAttempts    int               `json:"max_attempts"`
}

// JobResponse is the only shape ever marshaled for a job. It deliberately
// omits store.Job's tenant, worker, payload hash, idempotency key, log object
// key, and the secret env/stdin values.
type JobResponse struct {
	ID             string     `json:"id"`
	Status         string     `json:"status"`
	Image          string     `json:"image"`
	Argv           []string   `json:"argv"`
	EnvKeys        []string   `json:"env_keys"`
	HasStdin       bool       `json:"has_stdin"`
	TimeoutSeconds int        `json:"timeout_seconds"`
	CPUMillis      int        `json:"cpu_millis"`
	MemoryMB       int        `json:"memory_mb"`
	PIDsLimit      int        `json:"pids_limit"`
	Attempts       int        `json:"attempts"`
	MaxAttempts    int        `json:"max_attempts"`
	ExitCode       *int       `json:"exit_code"`
	FailureReason  *string    `json:"failure_reason"`
	LogBytes       *int64     `json:"log_bytes"`
	LogTruncated   bool       `json:"log_truncated"`
	CreatedAt      time.Time  `json:"created_at"`
	StartedAt      *time.Time `json:"started_at"`
	FinishedAt     *time.Time `json:"finished_at"`
	LeaseExpiresAt *time.Time `json:"lease_expires_at"`
}

func newJobResponse(job store.Job) JobResponse {
	argv := job.Argv
	if argv == nil {
		argv = []string{}
	}
	envKeys := job.EnvKeys
	if envKeys == nil {
		envKeys = []string{}
	}
	return JobResponse{
		ID:             job.ID,
		Status:         job.Status,
		Image:          job.Image,
		Argv:           argv,
		EnvKeys:        envKeys,
		HasStdin:       job.HasStdin,
		TimeoutSeconds: job.TimeoutSeconds,
		CPUMillis:      job.CPUMillis,
		MemoryMB:       job.MemoryMB,
		PIDsLimit:      job.PIDsLimit,
		Attempts:       job.Attempts,
		MaxAttempts:    job.MaxAttempts,
		ExitCode:       job.ExitCode,
		FailureReason:  job.FailureReason,
		LogBytes:       job.LogBytes,
		LogTruncated:   job.LogTruncated,
		CreatedAt:      job.CreatedAt,
		StartedAt:      job.StartedAt,
		FinishedAt:     job.FinishedAt,
		LeaseExpiresAt: job.LeaseExpiresAt,
	}
}

// submitJob validates and normalizes a job spec, hashes the canonical form for
// idempotency, and inserts it. Ordering matters: content type, body limit,
// strict decode, field bounds, defaults, canonical hash, then SQL.
func (s *Server) submitJob(w http.ResponseWriter, r *http.Request) {
	reject := func() {
		s.metrics.submitted.WithLabelValues("rejected").Inc()
	}

	tenant, ok := tenantFrom(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, codeUnauthorized, "missing bearer token")
		return
	}

	idemKey := r.Header.Get("Idempotency-Key")
	if issue := idempotencyKeyIssue(idemKey); issue != "" {
		reject()
		writeValidationError(w, []fieldDetail{{Field: "Idempotency-Key", Issue: issue}})
		return
	}

	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		reject()
		writeError(w, http.StatusUnsupportedMediaType, codeUnsupportedMediaType,
			"Content-Type must be application/json")
		return
	}

	body := http.MaxBytesReader(w, r.Body, maxBodyBytes)
	raw, err := io.ReadAll(body)
	if err != nil {
		reject()
		s.writeDecodeError(w, err)
		return
	}
	if hasDuplicateJSONKey(raw) {
		reject()
		writeValidationError(w, []fieldDetail{{
			Field: "body",
			Issue: "body contains a duplicate object key",
		}})
		return
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()

	var req submitRequest
	if err := dec.Decode(&req); err != nil {
		reject()
		s.writeDecodeError(w, err)
		return
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		reject()
		if err == nil {
			writeValidationError(w, []fieldDetail{{
				Field: "body",
				Issue: "body must contain exactly one JSON object",
			}})
			return
		}
		s.writeDecodeError(w, err)
		return
	}

	spec, details := normalizeAndValidate(&req, s.allowedImagePrefixes)
	if len(details) > 0 {
		reject()
		writeValidationError(w, details)
		return
	}

	canonicalBytes, err := json.Marshal(spec)
	if err != nil {
		s.logger().Error("encode canonical job spec", "error", err)
		writeInternal(w)
		return
	}
	payloadHash := sha256.Sum256(canonicalBytes)

	var stdin []byte
	if spec.Stdin != nil {
		stdin = make([]byte, len(*spec.Stdin))
		copy(stdin, *spec.Stdin)
	}

	job, created, err := s.store.SubmitJob(r.Context(), store.SubmitParams{
		TenantID:       tenant.ID,
		IdempotencyKey: idemKey,
		PayloadHash:    payloadHash,
		Image:          spec.Image,
		Argv:           spec.Argv,
		Env:            spec.Env,
		Stdin:          stdin,
		TimeoutSeconds: spec.TimeoutSeconds,
		CPUMillis:      spec.CPUMillis,
		MemoryMB:       spec.MemoryMB,
		PIDsLimit:      spec.PIDsLimit,
		MaxAttempts:    spec.MaxAttempts,
	})
	if errors.Is(err, store.ErrIdempotencyConflict) {
		s.metrics.submitted.WithLabelValues("conflict").Inc()
		writeError(w, http.StatusConflict, codeIdempotencyConflict,
			"Idempotency-Key was already used with a different payload")
		return
	}
	if err != nil {
		s.logger().Error("submit job", "error", err)
		writeInternal(w)
		return
	}

	status := http.StatusOK
	if created {
		s.metrics.submitted.WithLabelValues("created").Inc()
		status = http.StatusCreated
	} else {
		s.metrics.submitted.WithLabelValues("replayed").Inc()
	}
	writeJSON(w, status, newJobResponse(job))
}

// getJob returns one tenant-scoped job. A malformed ID is handled by
// jobIDParam before the store is touched.
func (s *Server) getJob(w http.ResponseWriter, r *http.Request) {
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
		s.logger().Error("get job", "error", err)
		writeInternal(w)
		return
	}
	writeJSON(w, http.StatusOK, newJobResponse(job))
}

var errDuplicateJSONKey = errors.New("duplicate JSON object key")

// hasDuplicateJSONKey walks the token stream of the raw body and reports
// whether any JSON object repeats a key. Malformed JSON is left to the
// decoder so its existing error messages stay unchanged.
func hasDuplicateJSONKey(data []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(data))
	return errors.Is(scanJSONValue(dec), errDuplicateJSONKey)
}

func scanJSONValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := map[string]struct{}{}
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return err
			}
			key, ok := keyTok.(string)
			if !ok {
				return errors.New("object key is not a string")
			}
			if _, dup := seen[key]; dup {
				return errDuplicateJSONKey
			}
			seen[key] = struct{}{}
			if err := scanJSONValue(dec); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	case '[':
		for dec.More() {
			if err := scanJSONValue(dec); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	}
	return nil
}

func (s *Server) writeDecodeError(w http.ResponseWriter, err error) {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		writeError(w, http.StatusRequestEntityTooLarge, codeRequestTooLarge,
			"request body exceeds 128 KiB")
		return
	}
	writeValidationError(w, []fieldDetail{{Field: "body", Issue: decodeIssue(err)}})
}

func decodeIssue(err error) string {
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		if typeErr.Field != "" {
			return fmt.Sprintf("%s has the wrong type", typeErr.Field)
		}
		return "body has the wrong type"
	}
	if strings.Contains(err.Error(), "unknown field") {
		return "body contains an unknown field"
	}
	return "malformed JSON"
}

func idempotencyKeyIssue(key string) string {
	if key == "" {
		return "Idempotency-Key is required"
	}
	if len(key) > maxIdemKeySize {
		return "Idempotency-Key must be at most 128 bytes"
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x20 || key[i] > 0x7e {
			return "Idempotency-Key must be printable ASCII"
		}
	}
	return ""
}

// normalizeAndValidate applies every docs/spec.md §5 bound and returns the
// canonical spec with defaults filled. No SQL or hashing happens for a spec
// that fails here, so oversized input can never surface as a constraint error.
func normalizeAndValidate(req *submitRequest, allowedImages []string) (canonicalSpec, []fieldDetail) {
	var details []fieldDetail
	add := func(field, issue string) {
		details = append(details, fieldDetail{Field: field, Issue: issue})
	}

	ok, issue := validateImage(req.Image, allowedImages)
	if !ok {
		add("image", issue)
	}

	argv, err := decodeArgv(req.Argv)
	if err != nil {
		add("argv", err.Error())
		argv = []string{}
	}
	if len(argv) > maxArgvElements {
		add("argv", fmt.Sprintf("argv must have at most %d elements", maxArgvElements))
	}
	if argvBytes(argv) > maxArgvBytes {
		add("argv", "argv must total at most 64 KiB")
	}
	if argvHasNUL(argv) {
		add("argv", "argv elements must not contain NUL bytes")
	}

	env, err := decodeEnv(req.Env)
	if err != nil {
		add("env", err.Error())
		env = map[string]string{}
	}
	if len(env) > maxEnvKeys {
		add("env", fmt.Sprintf("env must have at most %d keys", maxEnvKeys))
	}
	if envBytes(env) > maxEnvBytes {
		add("env", "env must total at most 64 KiB")
	}
	for _, issue := range envIssues(env) {
		add("env", issue)
	}

	stdin, err := decodeOptionalString(req.Stdin)
	if err != nil {
		add("stdin", err.Error())
	}
	if stdin != nil && len(*stdin) > maxStdinBytes {
		add("stdin", "stdin must be at most 64 KiB")
	}
	if stdin != nil && strings.IndexByte(*stdin, 0) >= 0 {
		add("stdin", "stdin must not contain NUL bytes")
	}

	timeout := optionalIntOr(req.TimeoutSeconds, "timeout_seconds", defaultTimeoutSeconds, add)
	if timeout < 1 || timeout > 3600 {
		add("timeout_seconds", "timeout_seconds must be between 1 and 3600")
	}

	cpuMillis := optionalIntOr(req.CPUMillis, "cpu_millis", defaultCPUMillis, add)
	if cpuMillis < 100 || cpuMillis > 2000 {
		add("cpu_millis", "cpu_millis must be between 100 and 2000")
	}

	memoryMB := optionalIntOr(req.MemoryMB, "memory_mb", defaultMemoryMB, add)
	if memoryMB < 64 || memoryMB > 3072 {
		add("memory_mb", "memory_mb must be between 64 and 3072")
	}

	pidsLimit := optionalIntOr(req.PIDsLimit, "pids_limit", defaultPIDsLimit, add)
	if pidsLimit < 16 || pidsLimit > 512 {
		add("pids_limit", "pids_limit must be between 16 and 512")
	}

	maxAttempts := optionalIntOr(req.MaxAttempts, "max_attempts", defaultMaxAttempts, add)
	if maxAttempts < 1 || maxAttempts > 5 {
		add("max_attempts", "max_attempts must be between 1 and 5")
	}

	return canonicalSpec{
		Image:          req.Image,
		Argv:           argv,
		Env:            env,
		Stdin:          stdin,
		TimeoutSeconds: timeout,
		CPUMillis:      cpuMillis,
		MemoryMB:       memoryMB,
		PIDsLimit:      pidsLimit,
		MaxAttempts:    maxAttempts,
	}, details
}

func optionalIntOr(o optionalInt, field string, fallback int, add func(string, string)) int {
	if !o.Set {
		return fallback
	}
	if o.Null {
		add(field, field+" must be an integer, not null")
		return fallback
	}
	return o.Value
}

func decodeArgv(raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 {
		return []string{}, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, errors.New("argv must be an array of strings")
	}
	var items []json.RawMessage
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return nil, errors.New("argv must be an array of strings")
	}
	argv := make([]string, len(items))
	for i, item := range items {
		value, err := decodeJSONString(item)
		if err != nil {
			return nil, errors.New("argv elements must be strings")
		}
		argv[i] = value
	}
	return argv, nil
}

func decodeEnv(raw json.RawMessage) (map[string]string, error) {
	if len(raw) == 0 {
		return map[string]string{}, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errors.New("env must be an object with string values")
	}
	var items map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return nil, errors.New("env must be an object with string values")
	}
	env := make(map[string]string, len(items))
	for key, item := range items {
		value, err := decodeJSONString(item)
		if err != nil {
			return nil, errors.New("env values must be strings")
		}
		env[key] = value
	}
	return env, nil
}

func decodeOptionalString(raw json.RawMessage) (*string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	value, err := decodeJSONString(trimmed)
	if err != nil {
		return nil, errors.New("stdin must be a string or null")
	}
	return &value, nil
}

func decodeJSONString(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", errors.New("not a JSON string")
	}
	var value string
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return "", err
	}
	return value, nil
}

// validateImage requires repo@sha256:<64 lowercase hex> whose repository is
// under an allowlisted prefix. Prefixes match whole path segments, so
// "alpine" allows "alpine" and "alpine/git" but never "alpine-evil". An empty
// allowlist denies every image.
func validateImage(image string, allowed []string) (bool, string) {
	const pinned = "image must be pinned as repo@sha256:<64 lowercase hex>"
	at := strings.LastIndexByte(image, '@')
	if at < 0 || at == len(image)-1 {
		return false, pinned
	}
	repo, digest := image[:at], image[at+1:]
	if !digestRE.MatchString(digest) {
		return false, pinned
	}

	repo, ok := repoWithoutTag(repo)
	if !ok || repo == "" || !validRepo(repo) {
		return false, "image repository is invalid"
	}
	if !prefixAllowed(repo, allowed) {
		return false, "image repository is not allowlisted"
	}
	return true, ""
}

// validRepo accepts a Docker repository path with an optional registry host
// and port. Every path component must be a valid repository component, so
// "." / ".." / other non-canonical segments are rejected.
func validRepo(repo string) bool {
	segments := strings.Split(repo, "/")
	start := 0
	if len(segments) > 1 && (segments[0] == "localhost" ||
		strings.ContainsAny(segments[0], ".:")) {
		if !registryRE.MatchString(segments[0]) {
			return false
		}
		start = 1
	}
	for _, segment := range segments[start:] {
		if !repoComponentRE.MatchString(segment) {
			return false
		}
	}
	return true
}

// repoWithoutTag drops a trailing :tag, if any. A colon in a non-final path
// segment is a registry port and is kept. The tag itself must match the Docker
// tag grammar, so a malformed tag is rejected here before it can reach the
// jobs_image_digest check as a 500.
func repoWithoutTag(repo string) (string, bool) {
	lastSlash := strings.LastIndexByte(repo, '/')
	colon := strings.LastIndexByte(repo, ':')
	if colon > lastSlash {
		if colon == len(repo)-1 {
			return "", false
		}
		if !tagRE.MatchString(repo[colon+1:]) {
			return "", false
		}
		return repo[:colon], true
	}
	return repo, true
}

func prefixAllowed(repo string, allowed []string) bool {
	segments := strings.Split(repo, "/")
	for _, prefix := range allowed {
		if prefix == "" {
			continue
		}
		want := strings.Split(prefix, "/")
		if len(want) > len(segments) {
			continue
		}
		match := true
		for i := range want {
			if want[i] != segments[i] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func argvBytes(argv []string) int {
	total := 0
	for _, arg := range argv {
		total += len(arg)
	}
	return total
}

func argvHasNUL(argv []string) bool {
	for _, arg := range argv {
		if strings.IndexByte(arg, 0) >= 0 {
			return true
		}
	}
	return false
}

// envIssues validates env keys and values that Postgres and Docker cannot
// safely represent: NUL bytes (rejected by Postgres text/jsonb), empty or
// '='-bearing keys (which corrupt KEY=value container env), and control
// characters in keys. Keys are sorted so details are deterministic even though
// env is decoded into a map.
func envIssues(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	var issues []string
	seen := make(map[string]bool)
	addIssue := func(issue string) {
		if !seen[issue] {
			seen[issue] = true
			issues = append(issues, issue)
		}
	}
	for _, key := range keys {
		if key == "" {
			addIssue("env keys must not be empty")
		}
		if strings.IndexByte(key, '=') >= 0 {
			addIssue("env keys must not contain '='")
		}
		if strings.IndexByte(key, 0) >= 0 {
			addIssue("env keys must not contain NUL bytes")
		} else if hasControlByte(key) {
			addIssue("env keys must not contain control characters")
		}
		if strings.IndexByte(env[key], 0) >= 0 {
			addIssue("env values must not contain NUL bytes")
		}
	}
	return issues
}

func hasControlByte(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func envBytes(env map[string]string) int {
	total := 0
	for key, value := range env {
		total += len(key) + len(value)
	}
	return total
}
