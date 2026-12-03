package sandbox

import (
	"bytes"
	"testing"
)

// TestLogCap asserts a 5 MiB stream keeps the head and tail with the marker
// inside the 4 MiB budget, matching docs/spec.md §10.
func TestLogCap(t *testing.T) {
	const headBytes = 3 << 20
	const tailBytes = 2 << 20
	stream := append(bytes.Repeat([]byte("a"), headBytes), bytes.Repeat([]byte("b"), tailBytes)...)

	result, err := captureLog(bytes.NewReader(stream))
	if err != nil {
		t.Fatalf("captureLog: %v", err)
	}

	if !result.Truncated {
		t.Fatal("log was not truncated")
	}
	if result.Total != int64(len(stream)) {
		t.Fatalf("total = %d, want %d", result.Total, len(stream))
	}
	if len(result.Bytes) > MaxLogBytes {
		t.Fatalf("captured %d bytes, want <= %d", len(result.Bytes), MaxLogBytes)
	}

	markerBytes := []byte(marker)
	index := bytes.Index(result.Bytes, markerBytes)
	if index < 0 {
		t.Fatal("truncation marker missing")
	}
	head := result.Bytes[:index]
	tail := result.Bytes[index+len(markerBytes):]

	if len(head) == 0 {
		t.Fatal("head was dropped")
	}
	if len(tail) == 0 {
		t.Fatal("tail was dropped")
	}
	if got, want := len(head)+len(markerBytes)+len(tail), MaxLogBytes; got != want {
		t.Fatalf("head+marker+tail = %d, want exactly %d", got, want)
	}
	if got, want := len(tail), MaxLogBytes-len(head)-len(markerBytes); got != want {
		t.Fatalf("tail = %d, want %d", got, want)
	}
	if !bytes.Equal(head[:100], bytes.Repeat([]byte("a"), 100)) {
		t.Fatal("head does not start with the beginning of the stream")
	}
	if !bytes.Equal(tail[len(tail)-100:], bytes.Repeat([]byte("b"), 100)) {
		t.Fatal("tail does not end with the end of the stream")
	}
}

func TestLogCapture(t *testing.T) {
	tests := []struct {
		name          string
		input         []byte
		wantTruncated bool
		wantBytes     []byte
		wantTotal     int64
	}{
		{
			name:      "empty",
			input:     nil,
			wantBytes: []byte{},
		},
		{
			name:      "small stream is preserved verbatim",
			input:     []byte("hello stdout\nhello stderr\n"),
			wantBytes: []byte("hello stdout\nhello stderr\n"),
			wantTotal: 26,
		},
		{
			name:          "stream one byte over the tail budget truncates",
			input:         bytes.Repeat([]byte("x"), logHeadBytes+logTailBytes+1),
			wantTruncated: true,
			wantTotal:     int64(logHeadBytes + logTailBytes + 1),
		},
		{
			name:          "exactly max bytes still truncates",
			input:         bytes.Repeat([]byte("y"), MaxLogBytes),
			wantTruncated: true,
			wantTotal:     MaxLogBytes,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result, err := captureLog(bytes.NewReader(test.input))
			if err != nil {
				t.Fatalf("captureLog: %v", err)
			}
			if result.Truncated != test.wantTruncated {
				t.Fatalf("truncated = %v, want %v", result.Truncated, test.wantTruncated)
			}
			if result.Total != test.wantTotal {
				t.Fatalf("total = %d, want %d", result.Total, test.wantTotal)
			}
			if len(result.Bytes) > MaxLogBytes {
				t.Fatalf("captured %d bytes, want <= %d", len(result.Bytes), MaxLogBytes)
			}
			if test.wantBytes != nil && !bytes.Equal(result.Bytes, test.wantBytes) {
				t.Fatalf("bytes = %q, want %q", result.Bytes, test.wantBytes)
			}
		})
	}
}

// TestLogCaptureSplitWrites feeds the capture one byte at a time so the head
// boundary and tail ring are crossed mid-write.
func TestLogCaptureSplitWrites(t *testing.T) {
	input := bytes.Repeat([]byte("z"), logHeadBytes+1024)
	capture := newLogCapture()
	for i := range input {
		if _, err := capture.Write(input[i : i+1]); err != nil {
			t.Fatalf("write: %v", err)
		}
	}

	result := capture.Result()
	if result.Truncated {
		t.Fatal("log shorter than the capture budget was truncated")
	}
	if result.Total != int64(len(input)) {
		t.Fatalf("total = %d, want %d", result.Total, len(input))
	}
	if !bytes.Equal(result.Bytes, input) {
		t.Fatal("captured bytes differ from input")
	}
}
