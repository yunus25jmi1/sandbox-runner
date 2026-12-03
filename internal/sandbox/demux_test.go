package sandbox

import (
	"bytes"
	"encoding/binary"
	"io"
	"strings"
	"testing"
)

// oneByteReader forces every Read to return at most one byte, so frame headers
// and payloads are split across Read boundaries.
type oneByteReader struct {
	r io.Reader
}

func (o oneByteReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return o.r.Read(p[:1])
}

func frame(stream byte, payload []byte) []byte {
	header := make([]byte, frameHeaderLen)
	header[0] = stream
	binary.BigEndian.PutUint32(header[4:], uint32(len(payload)))
	return append(header, payload...)
}

func TestDemux(t *testing.T) {
	tests := []struct {
		name       string
		stream     []byte
		wantStdout string
		wantStderr string
	}{
		{
			name:       "split frames on both streams",
			stream:     append(append(frame(streamStdout, []byte("hello")), frame(streamStderr, []byte("err! err2"))...), frame(streamStdout, []byte("second"))...),
			wantStdout: "hellosecond",
			wantStderr: "err! err2",
		},
		{
			name:       "payload larger than one read",
			stream:     append(frame(streamStdout, bytes.Repeat([]byte("a"), 100_000)), frame(streamStderr, bytes.Repeat([]byte("b"), 100_000))...),
			wantStdout: string(bytes.Repeat([]byte("a"), 100_000)),
			wantStderr: string(bytes.Repeat([]byte("b"), 100_000)),
		},
		{
			name:       "unknown stream is discarded",
			stream:     append(append(frame(streamStdin, []byte("discard me")), frame(7, []byte("also discard"))...), frame(streamStdout, []byte("kept"))...),
			wantStdout: "kept",
			wantStderr: "",
		},
		{
			name:       "empty payload",
			stream:     append(frame(streamStdout, nil), frame(streamStderr, nil)...),
			wantStdout: "",
			wantStderr: "",
		},
		{
			name:       "empty stream",
			stream:     nil,
			wantStdout: "",
			wantStderr: "",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if err := demux(oneByteReader{r: bytes.NewReader(test.stream)}, &stdout, &stderr); err != nil {
				t.Fatalf("demux: %v", err)
			}
			if got := stdout.String(); got != test.wantStdout {
				t.Fatalf("stdout = %q, want %q", got, test.wantStdout)
			}
			if got := stderr.String(); got != test.wantStderr {
				t.Fatalf("stderr = %q, want %q", got, test.wantStderr)
			}
		})
	}
}

func TestDemuxTruncatedFrame(t *testing.T) {
	stream := frame(streamStdout, []byte("complete"))
	partial := frame(streamStdout, []byte("cut off"))
	stream = append(stream, partial[:frameHeaderLen+2]...)

	var stdout, stderr bytes.Buffer
	err := demux(oneByteReader{r: bytes.NewReader(stream)}, &stdout, &stderr)
	if err == nil {
		t.Fatal("demux accepted a truncated frame")
	}
	// Bytes copied before the truncation was detected are already delivered.
	if got := stdout.String(); !strings.HasPrefix(got, "complete") {
		t.Fatalf("stdout before error = %q, want prefix %q", got, "complete")
	}
}
