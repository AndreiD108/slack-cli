package personal_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFailuresBeforeTheDaemon(t *testing.T) {
	e := newEnv(t)
	e.put("acme", "T1", "U1", "xoxc-a", "xoxd-a")
	c := "--consent-code"
	for _, tc := range []struct {
		args  []string
		class string
		text  string
	}{
		{args: []string{"saved", "list", "--state", "done"}, class: "usage", text: "--state done"},
		{args: []string{"saved", "list", "--limit", "0"}, class: "usage"},
		{args: []string{"saved", "list", c, "x"}, class: "usage"},
		{args: []string{"saved", "add", "C1", "17", c, "x"}, class: "usage", text: "not a Slack ts"},
		{args: []string{"saved", "add", "C1", "1712345678.1", "--due", "tomorrow", c, "x"}, class: "usage", text: "--due"},
		{args: []string{"saved", "remove", "C1", c, "x"}, class: "usage"},
		{args: []string{"reminders", "add", "--text", "x", c, "x"}, class: "usage", text: "--at"},
		{args: []string{"reminders", "add", "--at", "1775383200", c, "x"}, class: "usage", text: "--text"},
		{args: []string{"reminders", "add", "--at", "1775383200", "--text", "x", "--conversation", "C1", "--ts", "1712345678.1", c, "x"}, class: "usage"},
		{args: []string{"reminders", "add", "--at", "1775383200", "--conversation", "C1", c, "x"}, class: "usage", text: "--ts"},
		{args: []string{"read", "unmark", "C1", c, "x"}, class: "usage", text: "--ts"},
		{args: []string{"read", "mark-thread", "C1", "abc", c, "x"}, class: "usage", text: "thread_ts"},
		{args: []string{"read", "mark", "C1"}, class: "daemon"},
		{args: []string{"sections", "move", "S1", c, "x"}, class: "usage", text: "--after"},
		{args: []string{"sections", "add", "S1", c, "x"}, class: "usage"},
		{args: []string{"sections", "list"}, class: "daemon"},
		{args: []string{"saved", "add", "C1", "1712345678.1", "--due", "2026-04-05T10:00:00Z", c, "x"}, class: "daemon"},
		{args: []string{"reminders", "add", "--at", "1775383200", "--text", "x", c, "x"}, class: "daemon"},
		{args: []string{"read", "mark-thread", "C1", "1712345678.1", c, "x"}, class: "daemon"},
	} {
		name := strings.Join(tc.args, " ")
		f := e.run(tc.args...).failure(t)
		assert.Equal(t, tc.class, f["class"], name)
		if tc.text != "" {
			assert.Contains(t, f["message"], tc.text, name)
		}
	}
}

func TestHelpDocumentsFields(t *testing.T) {
	e := newEnv(t)
	for _, args := range [][]string{
		{"saved", "list"}, {"reminders", "add"}, {"read", "unmark-thread"}, {"sections", "move"},
	} {
		r := e.run(append(args, "--help")...)
		assert.Equal(t, 0, r.code)
		assert.Contains(t, r.stdout, "Reply:", args)
	}
	r := e.run("read", "mark", "--help")
	assert.Contains(t, r.stdout, "--consent-code")
	assert.Contains(t, r.stdout, "local_pending")
	r = e.run("sections", "list", "--help")
	assert.Contains(t, r.stdout, "type (standard")
	assert.NotContains(t, r.stdout, "--consent-code")
}
