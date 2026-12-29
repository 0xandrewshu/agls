package agent

import (
	"bytes"
	"io"
	"os"
)

// tailBytes bounds how much of a transcript is read; they grow to many MB.
const tailBytes = 1 << 20

// tailLines returns the complete lines in the last tailBytes of a file, or nil
// if it can't be read.
func tailLines(path string) [][]byte {
	f, err := os.Open(path) //nolint:gosec // G304: transcript paths come from the agents' own state
	if err != nil {
		return nil
	}
	defer f.Close() //nolint:errcheck // read-only file: nothing to lose
	info, err := f.Stat()
	if err != nil {
		return nil
	}
	offset := max(info.Size()-tailBytes, 0)
	data, err := io.ReadAll(io.NewSectionReader(f, offset, info.Size()-offset))
	if err != nil {
		return nil
	}
	lines := bytes.Split(data, []byte("\n"))
	if offset > 0 {
		lines = lines[1:] // probably cut mid-line
	}
	return lines
}
