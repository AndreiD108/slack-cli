package wire

import (
	"encoding/json"
	"net/url"
)

// Draft routes; only ordinary draft management is exempt from consent.
const (
	PathDraftsList           = "/v1/drafts/list"
	PathDraftGet             = "/v1/drafts/get"
	PathDraftCreate          = "/v1/drafts/create"
	PathDraftEdit            = "/v1/drafts/edit"
	PathDraftDelete          = "/v1/drafts/delete"
	PathDraftEditConsented   = "/v1/drafts/edit-consented"
	PathDraftDeleteConsented = "/v1/drafts/delete-consented"
	PathDraftSend            = "/v1/drafts/send"
	OpDraftSend              = "drafts.send"
	PathDraftSchedule        = "/v1/drafts/schedule"
	OpDraftSchedule          = "drafts.schedule"
	CommandDraftsList        = "drafts list"
	OpDraftCreate            = "drafts.create"
	OpDraftEdit              = "drafts.edit"
	OpDraftDelete            = "drafts.delete"
)

// Draft is an active native draft. Blocks retain formatting that Text flattens.
type Draft struct {
	ID           string          `json:"id"`
	Version      string          `json:"version"`
	State        string          `json:"state"` // ordinary or scheduled
	ScheduledAt  string          `json:"scheduled_at,omitempty"`
	Attached     bool            `json:"attached"`
	Conversation string          `json:"conversation,omitempty"`
	Members      []string        `json:"members,omitempty"` // unopened DM destination
	ThreadTS     string          `json:"thread_ts,omitempty"`
	Broadcast    bool            `json:"broadcast,omitempty"`
	Text         string          `json:"text"`
	Blocks       json.RawMessage `json:"blocks"`
	Files        []File          `json:"files"`
	Attachments  json.RawMessage `json:"attachments,omitempty"`
}

// DraftsQuery pages active ordinary and scheduled drafts from the archive.
type DraftsQuery struct {
	Limit  int
	Cursor string
}

// Values encodes the draft listing query.
func (q DraftsQuery) Values() url.Values {
	v := url.Values{}
	setLimit(v, q.Limit)
	setNonEmpty(v, "cursor", q.Cursor)
	return v
}

// ParseDraftsQuery validates the draft listing query.
func ParseDraftsQuery(v url.Values) (DraftsQuery, error) {
	q := DraftsQuery{Cursor: v.Get("cursor")}
	var err error
	q.Limit, err = parseLimit(v, 100)
	return q, err
}

// DraftList is a local draft listing, including its polling coverage.
type DraftList struct {
	Items      []Draft     `json:"items"`
	NextCursor string      `json:"next_cursor,omitempty"`
	Freshness  []Freshness `json:"freshness,omitempty"`
}

// DraftReply is one local draft and its polling coverage.
type DraftReply struct {
	Draft     Draft       `json:"draft"`
	Freshness []Freshness `json:"freshness,omitempty"`
}

// DraftContent replaces text/blocks only when supplied; file paths add private
// uploads. Removing existing file references never deletes a Slack file.
type DraftContent struct {
	Text       *string         `json:"text,omitempty"`
	Blocks     json.RawMessage `json:"blocks,omitempty"`
	Files      []string        `json:"files,omitempty"`
	FileTitles []string        `json:"file_titles,omitempty"`
}

// DraftCreateRequest creates an ordinary draft in an unoccupied composer.
type DraftCreateRequest struct {
	AttemptID    string `json:"attempt_id"`
	Conversation string `json:"conversation"`
	ThreadTS     string `json:"thread_ts,omitempty"`
	Broadcast    bool   `json:"broadcast,omitempty"`
	DraftContent
}

// DraftEditRequest changes only the revision the caller inspected.
type DraftEditRequest struct {
	AttemptID string `json:"attempt_id"`
	ID        string `json:"id"`
	Version   string `json:"version"`
	DraftContent
	RemoveFiles []string `json:"remove_files,omitempty"`
}

// DraftTarget selects the inspected revision to delete or publish.
type DraftTarget struct {
	AttemptID string `json:"attempt_id"`
	ID        string `json:"id"`
	Version   string `json:"version"`
}

// DraftScheduleRequest pins a draft revision and an absolute Unix-second instant.
type DraftScheduleRequest struct {
	DraftTarget
	At int64 `json:"at"`
}

// DraftWritten is the checked remote draft after a create, edit, or schedule.
type DraftWritten struct {
	AttemptID string `json:"attempt_id"`
	Draft     Draft  `json:"draft"`
}

// DraftSent confirms publication separately from native draft consumption.
type DraftSent struct {
	AttemptID      string `json:"attempt_id"`
	ID             string `json:"id"`
	State          string `json:"state"`
	Conversation   string `json:"conversation"`
	TS             string `json:"ts"`
	CleanupPending bool   `json:"cleanup_pending,omitempty"`
}

// DraftDeleted confirms removal without deleting any referenced files.
type DraftDeleted struct {
	AttemptID string `json:"attempt_id"`
	ID        string `json:"id"`
	Version   string `json:"version"`
}
