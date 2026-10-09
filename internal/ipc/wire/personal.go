package wire

import "net/url"

// Organization read routes; every one acts for the X-Slack-CLI-Login login.
const (
	PathSaved     = "/v1/saved"     // list; SavedQuery
	PathReminders = "/v1/reminders" // list; SavedQuery without Conversation
	PathSections  = "/v1/sections"  // list
)

// Organization write paths: POSTs behind consent, like the other mutations.
const (
	PathSavedAdd         = "/v1/saved/add"          // SavedAddRequest
	PathSavedComplete    = "/v1/saved/complete"     // SavedTarget
	PathSavedRemove      = "/v1/saved/remove"       // SavedTarget
	PathReminderAdd      = "/v1/reminders/add"      // ReminderAddRequest
	PathReminderComplete = "/v1/reminders/complete" // ReminderTarget
	PathReminderDelete   = "/v1/reminders/delete"   // ReminderTarget
	PathReadMark         = "/v1/read/mark"          // ReadMarkRequest
	PathReadUnmark       = "/v1/read/unmark"        // ReadMarkRequest
	PathSectionCreate    = "/v1/sections/create"    // SectionCreateRequest
	PathSectionRename    = "/v1/sections/rename"    // SectionRenameRequest
	PathSectionDelete    = "/v1/sections/delete"    // SectionTarget
	PathSectionMove      = "/v1/sections/move"      // SectionMoveRequest
	PathSectionAdd       = "/v1/sections/add"       // SectionChannelsRequest
	PathSectionRemove    = "/v1/sections/remove"    // SectionChannelsRequest
)

// Organization operation names, stored on each attempt.
const (
	OpSavedAdd         = "saved.add"
	OpSavedComplete    = "saved.complete"
	OpSavedRemove      = "saved.remove"
	OpReminderAdd      = "reminders.add"
	OpReminderComplete = "reminders.complete"
	OpReminderDelete   = "reminders.delete"
	OpReadMark         = "read.mark"
	OpReadUnmark       = "read.unmark"
	OpSectionCreate    = "sections.create"
	OpSectionRename    = "sections.rename"
	OpSectionDelete    = "sections.delete"
	OpSectionMove      = "sections.move"
	OpSectionAdd       = "sections.add"
	OpSectionRemove    = "sections.remove"
)

// Cursor commands of the organization lists.
const (
	CommandSavedList     = "saved list"
	CommandRemindersList = "reminders list"
)

// Saved item states and types.
const (
	SavedOpen      = "open"
	SavedCompleted = "completed"
	SavedArchived  = "archived"

	SavedTypeMessage  = "message"
	SavedTypeReminder = "reminder"
)

// SavedQuery filters `saved list` and `reminders list`. No state filters
// none.
type SavedQuery struct {
	States       []string
	Conversation string // saved list only
	Limit        int
	Cursor       string
}

// Values encodes q as query parameters.
func (q SavedQuery) Values() url.Values {
	v := url.Values{}
	for _, s := range q.States {
		v.Add("state", s)
	}
	setNonEmpty(v, "conversation", q.Conversation)
	setLimit(v, q.Limit)
	setNonEmpty(v, "cursor", q.Cursor)
	return v
}

// ParseSavedQuery decodes Values; a bad value is a usage failure.
func ParseSavedQuery(v url.Values) (SavedQuery, error) {
	q := SavedQuery{States: v["state"], Conversation: v.Get("conversation"), Cursor: v.Get("cursor")}
	for _, s := range q.States {
		if s != SavedOpen && s != SavedCompleted && s != SavedArchived {
			return q, queryError("state", s)
		}
	}
	var err error
	q.Limit, err = parseLimit(v, DefaultDirectoryLimit)
	return q, err
}

// SavedItem is one entry of the login's Later list: a saved message
// (Conversation and TS) or a reminder (ID and Text). Times come as RFC 3339
// and Unix seconds; absent when unset.
type SavedItem struct {
	Type         string `json:"type"` // message or reminder
	ID           string `json:"id,omitempty"`
	Conversation string `json:"conversation,omitempty"`
	TS           string `json:"ts,omitempty"`
	State        string `json:"state"` // open, completed, archived
	Text         string `json:"text,omitempty"`
	Permalink    string `json:"permalink,omitempty"`
	CreatedAt    string `json:"created_at,omitempty"`
	CreatedUnix  int64  `json:"created_unix,omitempty"`
	DueAt        string `json:"due_at,omitempty"`
	DueUnix      int64  `json:"due_unix,omitempty"`
	DoneAt       string `json:"completed_at,omitempty"`
	DoneUnix     int64  `json:"completed_unix,omitempty"`
}

// SavedList is the `saved list` and `reminders list` reply.
type SavedList struct {
	Items      []SavedItem `json:"items"`
	NextCursor string      `json:"next_cursor,omitempty"`
	Freshness  []Freshness `json:"freshness"`
}

// Section is one sidebar section in sidebar order. Type is standard for the
// login's own sections; Slack's built-in ones (stars, channels,
// direct_messages, ...) cannot be renamed, moved, or deleted.
// ConversationsTruncated: Slack listed only the first page of them.
type Section struct {
	ID                     string   `json:"id"`
	Name                   string   `json:"name,omitempty"`
	Type                   string   `json:"type"`
	Emoji                  string   `json:"emoji,omitempty"`
	Conversations          []string `json:"conversations"`
	ConversationsTruncated bool     `json:"conversations_truncated,omitempty"`
}

// SectionList is the `sections list` reply.
type SectionList struct {
	Items     []Section   `json:"items"`
	Freshness []Freshness `json:"freshness"`
}

// SavedAddRequest saves a message; DueUnix > 0 sets a reminder on it.
type SavedAddRequest struct {
	AttemptID    string `json:"attempt_id"`
	Conversation string `json:"conversation"`
	TS           string `json:"ts"`
	DueUnix      int64  `json:"due_unix,omitempty"`
}

// SavedTarget names one saved message.
type SavedTarget struct {
	AttemptID    string `json:"attempt_id"`
	Conversation string `json:"conversation"`
	TS           string `json:"ts"`
}

// ReminderAddRequest sets a reminder: Text alone, or on the message
// Conversation/TS, which saves the message with a due time.
type ReminderAddRequest struct {
	AttemptID    string `json:"attempt_id"`
	Text         string `json:"text,omitempty"`
	AtUnix       int64  `json:"at_unix"`
	Conversation string `json:"conversation,omitempty"`
	TS           string `json:"ts,omitempty"`
}

// ReminderTarget names one reminder by its Later item id.
type ReminderTarget struct {
	AttemptID string `json:"attempt_id"`
	ID        string `json:"id"`
}

// SavedWritten is the reply to saved add/complete and reminders
// add/complete: the item as Slack holds it after the write.
type SavedWritten struct {
	AttemptID string    `json:"attempt_id"`
	Item      SavedItem `json:"item"`
}

// SavedRemoved is the reply to saved remove and reminders delete.
type SavedRemoved struct {
	AttemptID    string `json:"attempt_id"`
	Type         string `json:"type"`
	ID           string `json:"id,omitempty"`
	Conversation string `json:"conversation,omitempty"`
	TS           string `json:"ts,omitempty"`
}

// ReadMarkRequest moves a read marker: mark reads through TS (empty: the
// newest stored message), unmark makes TS and everything after it unread.
// ThreadTS selects a thread's marker instead of the conversation's.
type ReadMarkRequest struct {
	AttemptID    string `json:"attempt_id"`
	Conversation string `json:"conversation"`
	ThreadTS     string `json:"thread_ts,omitempty"`
	TS           string `json:"ts,omitempty"`
}

// ReadMarked is the reply to read mark and unmark: everything at or before
// LastRead is read.
type ReadMarked struct {
	AttemptID    string `json:"attempt_id"`
	Conversation string `json:"conversation"`
	ThreadTS     string `json:"thread_ts,omitempty"`
	LastRead     string `json:"last_read"`
}

// SectionCreateRequest creates a section, placed last.
type SectionCreateRequest struct {
	AttemptID string `json:"attempt_id"`
	Name      string `json:"name"`
	Emoji     string `json:"emoji,omitempty"`
}

// SectionRenameRequest renames a section; its emoji and place are kept.
type SectionRenameRequest struct {
	AttemptID string `json:"attempt_id"`
	Section   string `json:"section"`
	Name      string `json:"name"`
}

// SectionTarget names one section.
type SectionTarget struct {
	AttemptID string `json:"attempt_id"`
	Section   string `json:"section"`
}

// SectionMoveRequest places Section right after After.
type SectionMoveRequest struct {
	AttemptID string `json:"attempt_id"`
	Section   string `json:"section"`
	After     string `json:"after"`
}

// SectionChannelsRequest moves conversations into or out of a section.
type SectionChannelsRequest struct {
	AttemptID     string   `json:"attempt_id"`
	Section       string   `json:"section"`
	Conversations []string `json:"conversations"`
}

// SectionWritten is the reply to section create, rename, move, add, and
// remove: the section as Slack holds it after the write.
type SectionWritten struct {
	AttemptID string  `json:"attempt_id"`
	Section   Section `json:"section"`
}

// SectionDeleted is the reply to section delete.
type SectionDeleted struct {
	AttemptID string `json:"attempt_id"`
	Section   string `json:"section"`
}
