package sandbox

import "io"

const (
	// MaxLogBytes is the hard cap on captured output, marker included.
	MaxLogBytes = 4 << 20

	logHeadBytes = MaxLogBytes / 2
	marker       = "\n[truncated]\n"
	logTailBytes = MaxLogBytes - logHeadBytes - len(marker)
)

// LogResult is the bounded capture of a run's stdout and stderr.
type LogResult struct {
	Bytes     []byte
	Truncated bool
	Total     int64
}

// logCapture keeps the first logHeadBytes and the last logTailBytes written to
// it. The truncation marker fits inside MaxLogBytes, so a truncated log is
// always exactly MaxLogBytes long.
type logCapture struct {
	head  []byte
	tail  []byte
	total int64
}

func newLogCapture() *logCapture {
	return &logCapture{
		head: make([]byte, 0, logHeadBytes),
		tail: make([]byte, 0, logTailBytes),
	}
}

func (c *logCapture) Write(p []byte) (int, error) {
	written := len(p)
	c.total += int64(written)

	if room := logHeadBytes - len(c.head); room > 0 && len(p) > 0 {
		n := min(room, len(p))
		c.head = append(c.head, p[:n]...)
		p = p[n:]
	}
	if len(p) == 0 {
		return written, nil
	}

	c.tail = append(c.tail, p...)
	if excess := len(c.tail) - logTailBytes; excess > 0 {
		c.tail = c.tail[excess:]
	}
	return written, nil
}

// Result assembles the captured log. The marker is only inserted when bytes
// were actually dropped, and then counts against MaxLogBytes.
func (c *logCapture) Result() LogResult {
	if c.total <= int64(len(c.head)+len(c.tail)) {
		out := make([]byte, 0, len(c.head)+len(c.tail))
		out = append(out, c.head...)
		out = append(out, c.tail...)
		return LogResult{Bytes: out, Total: c.total}
	}

	out := make([]byte, 0, MaxLogBytes)
	out = append(out, c.head...)
	out = append(out, marker...)
	out = append(out, c.tail...)
	return LogResult{Bytes: out, Truncated: true, Total: c.total}
}

// captureLog copies r into a bounded LogResult.
func captureLog(r io.Reader) (LogResult, error) {
	capture := newLogCapture()
	if _, err := io.Copy(capture, r); err != nil {
		return capture.Result(), err
	}
	return capture.Result(), nil
}
