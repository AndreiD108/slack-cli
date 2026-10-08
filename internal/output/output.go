// Package output writes the agent-facing stdout contracts: one JSON document
// per finite command, flushed NDJSON records for streams.
package output

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

// Schema is the contract version every finite document carries.
const Schema = "slack-cli/v1"

// WriteDocument writes {"schema", "kind", ...payload} as one JSON line.
// payload must encode as a JSON object without "schema" or "kind" keys.
// The document is fully encoded before anything reaches w.
func WriteDocument(w io.Writer, kind string, payload any) error {
	fields, err := encodeObject(payload)
	if err != nil {
		return fmt.Errorf("encode %s document: %w", kind, err)
	}
	var buf bytes.Buffer
	buf.WriteString(`{"schema":`)
	writeString(&buf, Schema)
	buf.WriteString(`,"kind":`)
	writeString(&buf, kind)
	if len(fields) > 0 {
		buf.WriteByte(',')
		buf.Write(fields)
	}
	buf.WriteString("}\n")
	return writeAll(w, buf.Bytes())
}

// encodeObject returns the members of payload's JSON object without braces.
func encodeObject(payload any) ([]byte, error) {
	if payload == nil {
		return nil, nil
	}
	raw, err := marshal(payload)
	if err != nil {
		return nil, err
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) < 2 || raw[0] != '{' {
		return nil, fmt.Errorf("payload %T is not a JSON object", payload)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		return nil, err
	}
	for _, reserved := range []string{"schema", "kind"} {
		if _, ok := keys[reserved]; ok {
			return nil, fmt.Errorf("payload %T sets reserved key %q", payload, reserved)
		}
	}
	return bytes.TrimSpace(raw[1 : len(raw)-1]), nil
}

func marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeString(buf *bytes.Buffer, s string) {
	raw, _ := marshal(s)
	buf.Write(bytes.TrimSpace(raw))
}

func writeAll(w io.Writer, data []byte) error {
	n, err := w.Write(data)
	if err != nil {
		return err
	}
	if n != len(data) {
		return io.ErrShortWrite
	}
	return nil
}
