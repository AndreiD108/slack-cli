package content_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestReadFailuresBeforeTheDaemon(t *testing.T) {
	e := newEnv(t)
	e.put("acme", "T1", "U1", "xoxc-a", "xoxd-a")
	for _, tc := range []struct {
		args  []string
		class string
		code  int
		step  string
	}{
		{args: []string{"conversations", "list", "--consent-code", "x"}, class: "usage", code: 2},
		{args: []string{"messages", "get", "C1", "1.2", "--consent-code", "x"}, class: "usage", code: 2},
		{args: []string{"conversations", "list", "--joined", "--unjoined"}, class: "usage", code: 2},
		{args: []string{"conversations", "list", "--kind", "public"}, class: "usage", code: 2, step: "conversations list --help"},
		{args: []string{"messages", "history", "C1", "--since", "yesterday"}, class: "usage", code: 2, step: "RFC 3339"},
		{args: []string{"messages", "history", "C1", "--until", "2026-13-01"}, class: "usage", code: 2, step: "messages history --help"},
		{args: []string{"members", "list", "--format", "prose"}, class: "usage", code: 2},
		{args: []string{"messages", "history", "C1", "--limit", "0"}, class: "usage", code: 2, step: "messages history --help"},
		{args: []string{"conversations", "list", "--limit", "1001"}, class: "usage", code: 2},
		{args: []string{"threads", "replies", "C1"}, class: "usage", code: 2},
		{args: []string{"conversations", "monitoring", "C1", "yes"}, class: "usage", code: 2, step: "conversations monitoring --help"},
		{args: []string{"conversations", "monitoring", "C1"}, class: "usage", code: 2},
		{args: []string{"conversations", "monitoring", "C1", "on", "--consent-code", "x"}, class: "usage", code: 2},
		{args: []string{"messages", "history", "C1", "--contains", ""}, class: "usage", code: 2, step: "messages history --help"},
		{args: []string{"messages", "list", "--contains="}, class: "usage", code: 2, step: "messages list --help"},
		{args: []string{"messages", "list", "--contains", "Q&A"}, class: "daemon", code: 8},
		{args: []string{"conversations", "monitoring", "C1", "on"}, class: "daemon", code: 8},
		{args: []string{"conversations", "list"}, class: "daemon", code: 8},
		{args: []string{"conversations", "get", "C1"}, class: "daemon", code: 8},
		{args: []string{"conversations", "resolve", "#general"}, class: "daemon", code: 8},
		{args: []string{"members", "list", "--bot=false"}, class: "daemon", code: 8},
		{args: []string{"members", "get", "U1"}, class: "daemon", code: 8},
		{args: []string{"members", "resolve", "ana"}, class: "daemon", code: 8},
		{args: []string{"messages", "history", "C1", "--since", "2026-04-05", "--until", "1712345678.5"}, class: "daemon", code: 8},
		{args: []string{"messages", "get", "C1", "1712345678.000100"}, class: "daemon", code: 8},
		{args: []string{"threads", "replies", "C1", "1712345678.000100"}, class: "daemon", code: 8},
		{args: []string{"messages", "around", "C1", "1.2", "--before", "-1"}, class: "usage", code: 2, step: "messages around --help"},
		{args: []string{"messages", "around", "C1", "1.2", "--after", "101"}, class: "usage", code: 2, step: "messages around --help"},
		{args: []string{"messages", "around", "C1"}, class: "usage", code: 2},
		{args: []string{"messages", "around", "C1", "1.2", "--before", "0", "--after", "100", "--full"}, class: "daemon", code: 8},
		{args: []string{"messages", "history", "C1", "--replies"}, class: "daemon", code: 8},
		{args: []string{"messages", "list", "--joined", "--unjoined"}, class: "usage", code: 2},
		{args: []string{"messages", "list", "--type", "public"}, class: "usage", code: 2},
		{args: []string{"messages", "list", "--since", "tomorrow"}, class: "usage", code: 2},
		{args: []string{"messages", "list", "--since", "2026-10-02", "--until", "2026-10-01"}, class: "usage", code: 2},
		{args: []string{"messages", "list", "--limit", "1001"}, class: "usage", code: 2},
		{args: []string{"messages", "list", "--consent-code", "x"}, class: "usage", code: 2},
		{args: []string{"messages", "list", "--user", "U1", "--type", "dm", "--since", "2026-10-01", "--until", "2026-10-02", "--full"}, class: "daemon", code: 8},
	} {
		name := strings.Join(tc.args, " ")
		r := e.run(tc.args...)
		f := r.failure(t)
		assert.Equal(t, tc.class, f["class"], name)
		assert.Equal(t, tc.code, r.code, name)
		assert.NotEmpty(t, f["next_step"], name)
		if tc.step != "" {
			assert.Contains(t, f["next_step"], tc.step, name)
		}
	}
}

func TestReadHelpNamesFieldInputs(t *testing.T) {
	e := newEnv(t)
	for args, wants := range map[string][]string{
		"messages history --help":         {"thread_ts", "threads replies", "messages get", "next_cursor", "freshness"},
		"threads replies --help":          {"replies_pending", "parent"},
		"messages around --help":          {"anchor", "container", "threads replies"},
		"conversations list --help":       {"input to messages history", "--kind channel|private|dm|group_dm", "monitoring_override"},
		"conversations monitoring --help": {"search --monitoring", "no consent code", "95% of at least 100"},
		"members resolve --help":          {"never by position", "members get"},
	} {
		r := e.run(strings.Fields(args)...)
		assert.Equal(t, 0, r.code, args)
		for _, w := range wants {
			assert.Contains(t, r.stdout, w, args)
		}
	}
}
