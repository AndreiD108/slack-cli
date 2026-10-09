package output

import (
	"bytes"
	"fmt"
	"io"
	"slices"
)

type flusher interface{ Flush() error }

// StreamWriter writes NDJSON records, one {"kind", ...record} object per
// line, flushed after every line.
type StreamWriter struct {
	w       io.Writer
	started bool
}

// NewStreamWriter returns a writer for w. If w has Flush() error, it is
// called after each line.
func NewStreamWriter(w io.Writer) *StreamWriter {
	return &StreamWriter{w: w}
}

// Write emits one record. record follows WriteDocument's payload rules.
func (s *StreamWriter) Write(kind string, record any) error {
	fields, err := encodeObject(record)
	if err != nil {
		return fmt.Errorf("encode %s record: %w", kind, err)
	}
	var buf bytes.Buffer
	buf.WriteString(`{"kind":`)
	writeString(&buf, kind)
	if len(fields) > 0 {
		buf.WriteByte(',')
		buf.Write(fields)
	}
	buf.WriteString("}\n")
	if err := writeAll(s.w, buf.Bytes()); err != nil {
		return err
	}
	s.started = true
	if f, ok := s.w.(flusher); ok {
		return f.Flush()
	}
	return nil
}

// Forward emits a record another StreamWriter already encoded, such as a
// daemon stream line; it must be one {"kind",...} object.
func (s *StreamWriter) Forward(line []byte) error {
	line = bytes.TrimSpace(line)
	if !bytes.HasPrefix(line, []byte(`{"kind":`)) || !bytes.HasSuffix(line, []byte("}")) {
		return fmt.Errorf("forwarded line is not a stream record: %.80q", line)
	}
	if err := writeAll(s.w, append(slices.Clip(line), '\n')); err != nil {
		return err
	}
	s.started = true
	if f, ok := s.w.(flusher); ok {
		return f.Flush()
	}
	return nil
}

// Started reports whether any record reached the writer.
func (s *StreamWriter) Started() bool { return s.started }
