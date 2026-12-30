package wire

// PathSyncStatus reports each login's synchronization progress. Query
// parameter login narrows the reply to one login.
const PathSyncStatus = "/v1/sync/status"

// PathSyncPurge deletes the login's stored messages older than its history
// cutoffs, then compacts the archive; consented, no body.
const PathSyncPurge = "/v1/sync/purge"

// Purge states.
const (
	PurgeRunning = "running"
	PurgeDone    = "done"
)

// SyncPurge is the POST /v1/sync/purge reply and a login's purge in sync
// status: while it runs, and its result once after.
type SyncPurge struct {
	State           string `json:"state"`
	MessagesDeleted int64  `json:"messages_deleted"`
	ThreadsKept     int64  `json:"threads_kept"`
	BytesReclaimed  int64  `json:"bytes_reclaimed"`
	// NextStep: while running, where its result appears.
	NextStep string `json:"next_step,omitempty"`
	// Error: a purge that outlived its request and failed; its deletions,
	// when MessagesDeleted counts any, are committed.
	Error *ErrorBody `json:"error,omitempty"`
}

// SyncStatus is the GET /v1/sync/status reply.
type SyncStatus struct {
	Logins []SyncLogin `json:"logins"`
}

// Sync states of a login.
const (
	SyncSyncing  = "syncing"  // units pending
	SyncIdle     = "idle"     // running with nothing to fetch until the feed or a rescan
	SyncStarting = "starting" // enabled, not yet planned
	SyncDisabled = "disabled"
	SyncExpired  = "expired"
	SyncBlocked  = "blocked"
	SyncPurging  = "purging" // an archive purge holds the daemon; sync resumes after it
)

// SyncLogin is one login's synchronization progress.
type SyncLogin struct {
	Login     string `json:"login"`
	Workspace string `json:"workspace"`
	TeamID    string `json:"team_id"`
	State     string `json:"state"`
	NextStep  string `json:"next_step,omitempty"`
	// Phase is the priority class being worked: bootstrap, reconcile, repair,
	// history, refresh.
	Phase    string    `json:"phase,omitempty"`
	Tiers    SyncTiers `json:"tiers"`
	Feed     SyncFeed  `json:"feed"`
	Messages int64     `json:"messages"`
	// MessagesPerMinute: messages sync stored over the last minute, live
	// feed excluded; present only while syncing.
	MessagesPerMinute *int64 `json:"messages_per_minute,omitempty"`
	// OldestTS is the oldest Slack timestamp any member conversation's
	// coverage reaches.
	OldestTS string `json:"oldest_ts,omitempty"`
	// HistoryDays and HistoryFloorTS bound the first crawl: history passes
	// stop at the floor (a Slack timestamp), fixed at the first login minus
	// HistoryDays. Conversations stopped there count as done (capped) until
	// the floor moves older.
	HistoryDays    int64  `json:"history_days"`
	HistoryFloorTS string `json:"history_floor_ts,omitempty"`
	// UnjoinedHistoryDays replaces HistoryDays for unjoined public channels;
	// absent while they follow it, 0 when none of their history is read.
	UnjoinedHistoryDays *int64         `json:"unjoined_history_days,omitempty"`
	PaceIntervalMS      int64          `json:"pace_interval_ms"`
	LastError           *SyncLastError `json:"last_error,omitempty"`
	// Purge: the login's archive purge while it runs, then its result in the
	// next status reply only.
	Purge *SyncPurge `json:"purge,omitempty"`
}

// SyncTiers counts conversations per stage of the sync priority.
type SyncTiers struct {
	// Segments: member history in layers, newest first. Sync finishes each
	// layer for every member conversation, DMs and group DMs before
	// channels, before it starts the next. The first is hydration; the last
	// reaches the history floor.
	Segments []SyncSegment `json:"segments"`
	// Partial: member conversations whose coverage is frozen, by reason.
	Partial map[string]int `json:"partial,omitempty"`
	// Repair: present while a feed outage is owed a repair pass (the
	// reconciliation after it re-read only what was posted meanwhile): member
	// conversations active in the 2 weekdays before it, re-read and still to
	// re-read.
	Repair *SyncProgress `json:"repair,omitempty"`
	// Unjoined: public channels the login is not in, read last.
	Unjoined SyncUnjoined `json:"unjoined"`
}

// SyncSegment is one history layer: member conversations stored back to
// UntilDays ago (the last: to the oldest message Slack returns or to the
// history floor, partial ones included), and those still going back.
type SyncSegment struct {
	UntilDays int64 `json:"until_days"`
	SyncProgress
}

// SyncUnjoined is the progress of unjoined public channels, which get no
// live updates: periodic rescans refresh them.
type SyncUnjoined struct {
	// History: channels stored back to the oldest message Slack returns or to
	// the history floor, and those still going back.
	History SyncProgress `json:"history"`
	// NotMember: channels whose history Slack refuses to a non-member; only
	// their name, topic, and purpose are stored.
	NotMember int `json:"not_member"`
	// NotFound: channels Slack no longer has (deleted or no longer shared);
	// their stored history stays. Counted in neither History nor NotMember.
	NotFound int `json:"not_found,omitempty"`
	// RescanEvery is how often each channel's new messages are read, e.g. "24h".
	RescanEvery string `json:"rescan_every"`
	// OldestRescanAt is the earliest time any readable unarchived channel's
	// newest messages were last read (RFC 3339); none when no such channel
	// was read yet. Archived channels are read once, never rescanned.
	OldestRescanAt string `json:"oldest_rescan_at,omitempty"`
}

// Feed states.
const (
	FeedLive       = "live"       // changes are stored as they happen
	FeedConnecting = "connecting" // not connected yet since sync started
	FeedDown       = "down"       // the connection dropped; reconnecting
	FeedOff        = "off"        // sync is not running for this login
)

// SyncFeed is the login's live change feed and how far member conversations
// are reconciled with it.
type SyncFeed struct {
	State string `json:"state"`
	Since string `json:"since,omitempty"` // RFC 3339; when State began
	// Current: member conversations whose stored history matches Slack up to
	// the feed.
	Current int `json:"current"`
	// Reconciling: member conversations past their first segment that wait for a
	// reconciliation with Slack (after hydration or a feed outage); their
	// recent changes may be missing until it runs.
	Reconciling int `json:"reconciling"`
	// IgnoredEvents counts event types the feed received and does not store.
	IgnoredEvents map[string]int `json:"ignored_events,omitempty"`
}

// SyncProgress is done and remaining conversations of one stage.
type SyncProgress struct {
	Done int `json:"done"`
	// Exhausted and Capped split Done for the last segment and unjoined
	// history: stored back to the oldest message Slack returns, and stopped
	// at the history floor with older messages left on Slack. Zero elsewhere.
	Exhausted int `json:"exhausted,omitempty"`
	Capped    int `json:"capped,omitempty"`
	Remaining int `json:"remaining"`
	// RatePerHour and ETASeconds: conversations finished per hour since the
	// stage started in this daemon run, and the time left at that rate.
	// Present only while the stage is pending and has finished one since.
	RatePerHour float64 `json:"rate_per_hour,omitempty"`
	ETASeconds  int64   `json:"eta_seconds,omitempty"`
}

// SyncLastError is the login's most recent sync failure; units retry with
// backoff on their own.
type SyncLastError struct {
	Unit    string `json:"unit"`
	Message string `json:"message"`
	At      string `json:"at"` // RFC 3339
}
