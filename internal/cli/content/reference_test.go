package content_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestURLSignatureFailures(t *testing.T) {
	e := newEnv(t)
	channel := "https://sample.slack.com/archives/C1"
	message := channel + "/p1700000000000001"
	for _, args := range [][]string{
		{"messages", "get", channel},
		{"messages", "around", channel},
		{"threads", "replies", channel},
		{"messages", "get", message, "1700000000.000002"},
		{"messages", "around", message, "1700000000.000002"},
		{"threads", "replies", message, "1700000000.000002"},
		{"messages", "history", message, "1700000000.000002"},
		{"messages", "get", "https://app.slack.com/client/T1/C1?thread_ts=1700000000.000001"},
		{"messages", "get", "https://sample.slack.com/archives/C1/pbad"},
	} {
		r := e.run(args...)
		assert.Equal(t, 2, r.code, args)
		assert.Equal(t, "usage", r.failure(t)["class"], args)
	}
	for _, args := range [][]string{
		{"messages", "history", channel},
		{"messages", "get", message},
		{"messages", "around", message},
		{"threads", "replies", message},
		{"threads", "replies", "https://app.slack.com/client/T1/C1?thread_ts=1700000000.000001"},
	} {
		assert.Equal(t, 8, e.run(args...).code, args)
	}
}
