package sandbox

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	frameHeaderLen = 8

	streamStdin  = 0
	streamStdout = 1
	streamStderr = 2
)

// demux splits Docker's multiplexed attach stream into stdout and stderr. Each
// frame is an 8-byte header (stream byte, three reserved bytes, big-endian
// uint32 payload length) followed by the payload. Frames whose stream byte is
// not stdout or stderr are drained and discarded.
func demux(r io.Reader, stdout, stderr io.Writer) error {
	header := make([]byte, frameHeaderLen)
	for {
		if _, err := io.ReadFull(r, header); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("read frame header: %w", err)
		}
		size := int64(binary.BigEndian.Uint32(header[4:frameHeaderLen]))

		var dst io.Writer
		switch header[0] {
		case streamStdout:
			dst = stdout
		case streamStderr:
			dst = stderr
		case streamStdin:
			dst = io.Discard
		default:
			dst = io.Discard
		}

		if _, err := io.CopyN(dst, r, size); err != nil {
			return fmt.Errorf("read %d-byte stream %d frame: %w", size, header[0], err)
		}
	}
}
