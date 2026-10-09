package harness

import (
	"crypto/rand"
	"encoding/hex"
	"time"
)

// RunID tags every fixture one run creates.
type RunID string

// NewRunID is unique per run: UTC seconds plus random bytes.
func NewRunID(now time.Time) RunID {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	return RunID("smoke-" + now.UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b))
}

// Name is the name for a fixture of the given kind, prefixed with the run id.
func (r RunID) Name(kind string) string { return string(r) + "-" + kind }
