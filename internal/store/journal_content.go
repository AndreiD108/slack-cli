package store

import (
	"bytes"
	"encoding/json"
	"reflect"
)

func sameJournalContent(a, b Message) bool {
	return a.User == b.User && a.Subtype == b.Subtype && a.Text == b.Text && a.BotName == b.BotName &&
		replyParent(a) == replyParent(b) && sameJSON(a.Attachments, b.Attachments) && sameJournalFiles(a.Files, b.Files)
}

func replyParent(m Message) string {
	if m.ThreadTS == m.TS {
		return ""
	}
	return m.ThreadTS
}

func sameJSON(a, b json.RawMessage) bool {
	if bytes.Equal(a, b) {
		return true
	}
	var x, y any
	if len(a) > 0 {
		if err := json.Unmarshal(a, &x); err != nil {
			return false
		}
	}
	if len(b) > 0 {
		if err := json.Unmarshal(b, &y); err != nil {
			return false
		}
	}
	return reflect.DeepEqual(x, y)
}

// Slack file shares, URLs, and access flags can change without an attachment edit.
func sameJournalFiles(a, b json.RawMessage) bool {
	type fileContent struct {
		ID       string
		Name     string
		Title    string
		Mimetype string
		Size     int64
	}
	var x, y []fileContent
	if len(a) > 0 {
		if err := json.Unmarshal(a, &x); err != nil {
			return sameJSON(a, b)
		}
	}
	if len(b) > 0 {
		if err := json.Unmarshal(b, &y); err != nil {
			return sameJSON(a, b)
		}
	}
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}
