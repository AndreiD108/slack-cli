package auth

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

const registryVersion = 1

// Registry is the decrypted registry document.
type Registry struct {
	Version int `json:"version"`
	// Revision increments on every write; the daemon reports it after reload.
	Revision uint64  `json:"revision"`
	Active   string  `json:"active"` // "" when no login is active
	Logins   []Login `json:"logins"`
}

// Login is one workspace session. XOXC and XOXD exist only inside the
// encrypted envelope and in daemon memory.
type Login struct {
	Name      string `json:"name"`
	Workspace string `json:"workspace"` // host, e.g. acme.slack.com
	TeamID    string `json:"team_id"`
	TeamName  string `json:"team_name"`
	UserID    string `json:"user_id"`
	UserName  string `json:"user_name"`
	XOXC      string `json:"xoxc"`
	XOXD      string `json:"xoxd"` // URL-decoded
	// Generation is the registry revision that stored this session; it grows
	// with every replacement and is never reused.
	Generation  uint64          `json:"generation"`
	Consent     ConsentVerifier `json:"consent"`
	SyncEnabled bool            `json:"sync_enabled"`
	// UnjoinedRescanSeconds is how often unjoined public channels are re-read;
	// 0 means DefaultUnjoinedRescan.
	UnjoinedRescanSeconds int64 `json:"unjoined_rescan_seconds,omitempty"`
	// HistoryDays bounds the first crawl: nothing older than HistoryAnchorAt
	// minus HistoryDays is fetched. The anchor is the first login time and
	// survives re-login, so the floor is fixed, not rolling. A registry
	// written before the fields existed adopts the defaults at load.
	HistoryDays     int64     `json:"history_days"`
	HistoryAnchorAt time.Time `json:"history_anchor_at"`
	// UnjoinedHistoryDays overrides HistoryDays for public channels the login
	// has not joined; nil inherits HistoryDays, 0 reads none of them.
	UnjoinedHistoryDays *int64    `json:"unjoined_history_days,omitempty"`
	Expired             *Expiry   `json:"expired,omitempty"`
	LoggedInAt          time.Time `json:"logged_in_at"`
}

// Bounds and default of a login's unjoined rescan period.
const (
	DefaultUnjoinedRescan = 24 * time.Hour
	MinUnjoinedRescan     = time.Hour
	MaxUnjoinedRescan     = 30 * 24 * time.Hour
)

// Bounds and default of a login's history days.
const (
	DefaultHistoryDays int64 = 60
	MinHistoryDays     int64 = 60
	MaxHistoryDays     int64 = 9999
)

// History is a login's history settings, as the daemon copies them.
type History struct {
	Days         int64
	UnjoinedDays *int64 // nil inherits Days
	AnchorAt     time.Time
}

// History returns l's history settings.
func (l *Login) History() History {
	h := History{Days: l.HistoryDays, AnchorAt: l.HistoryAnchorAt}
	if l.UnjoinedHistoryDays != nil {
		days := *l.UnjoinedHistoryDays
		h.UnjoinedDays = &days
	}
	return h
}

// EffectiveUnjoinedDays is the history days of unjoined public channels.
func (h History) EffectiveUnjoinedDays() int64 {
	if h.UnjoinedDays != nil {
		return *h.UnjoinedDays
	}
	return h.Days
}

// UnjoinedOff reports whether an override of 0 stops unjoined public
// channels from storing history.
func (h History) UnjoinedOff() bool { return h.UnjoinedDays != nil && *h.UnjoinedDays == 0 }

// Floor is the only effective history floor: the oldest time a
// conversation's history passes fetch, from the unjoined days for an
// unjoined public channel (store.UnjoinedPublic) and Days otherwise. Zero
// without an anchor, which means no floor.
func (h History) Floor(unjoinedPublic bool) time.Time {
	if h.AnchorAt.IsZero() {
		return time.Time{}
	}
	days := h.Days
	if unjoinedPublic {
		days = h.EffectiveUnjoinedDays()
	}
	return h.AnchorAt.Add(-time.Duration(days) * 24 * time.Hour)
}

// HistoryFloor is the floor of the login's member conversations.
func (l *Login) HistoryFloor() time.Time { return l.History().Floor(false) }

// ValidHistoryDays reports whether days is within the history bounds.
func ValidHistoryDays(days int64) bool { return days >= MinHistoryDays && days <= MaxHistoryDays }

// ValidUnjoinedHistoryDays reports whether days may override the history
// days of unjoined public channels.
func ValidUnjoinedHistoryDays(days int64) bool { return days >= 0 && days <= MaxHistoryDays }

// adoptHistory fills the history fields of a login stored before they
// existed: the default days, anchored at its login time.
func (l *Login) adoptHistory() {
	if l.HistoryDays == 0 {
		l.HistoryDays = DefaultHistoryDays
	}
	if l.HistoryAnchorAt.IsZero() {
		l.HistoryAnchorAt = l.LoggedInAt
	}
}

// UnjoinedRescan is the login's effective unjoined rescan period.
func (l *Login) UnjoinedRescan() time.Duration {
	if l.UnjoinedRescanSeconds <= 0 {
		return DefaultUnjoinedRescan
	}
	return time.Duration(l.UnjoinedRescanSeconds) * time.Second
}

// FormatPeriod renders d without zero minute and second parts: "24h", "1h30m".
func FormatPeriod(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// Expiry records Slack rejecting a login's session.
type Expiry struct {
	At         time.Time `json:"at"`
	Generation uint64    `json:"generation"` // the session generation Slack rejected
	Reason     string    `json:"reason"`     // Slack's error code
}

// Summary is a login without secrets, as commands report it.
type Summary struct {
	Name          string     `json:"name"`
	Workspace     string     `json:"workspace"`
	TeamID        string     `json:"team_id"`
	TeamName      string     `json:"team_name"`
	UserID        string     `json:"user_id"`
	UserName      string     `json:"user_name"`
	Active        bool       `json:"active"`
	Expired       bool       `json:"expired"`
	ExpiredAt     *time.Time `json:"expired_at,omitempty"`
	ExpiredReason string     `json:"expired_reason,omitempty"`
	SyncEnabled   bool       `json:"sync_enabled"`
	// UnjoinedRescan is how often unjoined public channels are re-read, e.g. "24h".
	UnjoinedRescan string `json:"unjoined_rescan"`
	// HistoryDays and HistoryFloorAt bound the first crawl: nothing older
	// than HistoryFloorAt (RFC 3339) is fetched.
	HistoryDays    int64     `json:"history_days"`
	HistoryFloorAt time.Time `json:"history_floor_at"`
	// UnjoinedHistoryDays is the override for unjoined public channels,
	// absent while they inherit HistoryDays; EffectiveUnjoinedHistoryDays is
	// what applies (0: none of their history is read).
	UnjoinedHistoryDays          *int64    `json:"unjoined_history_days,omitempty"`
	EffectiveUnjoinedHistoryDays int64     `json:"effective_unjoined_history_days"`
	Generation                   uint64    `json:"generation"`
	LoggedInAt                   time.Time `json:"logged_in_at"`
}

// Summary returns the redacted view of l.
func (l *Login) Summary(active bool) Summary {
	s := Summary{
		Name: l.Name, Workspace: l.Workspace, TeamID: l.TeamID, TeamName: l.TeamName,
		UserID: l.UserID, UserName: l.UserName, Active: active, SyncEnabled: l.SyncEnabled,
		UnjoinedRescan: FormatPeriod(l.UnjoinedRescan()), HistoryDays: l.HistoryDays, HistoryFloorAt: l.HistoryFloor(),
		UnjoinedHistoryDays: l.History().UnjoinedDays, EffectiveUnjoinedHistoryDays: l.History().EffectiveUnjoinedDays(),
		Generation: l.Generation, LoggedInAt: l.LoggedInAt,
	}
	if l.Expired != nil {
		at := l.Expired.At
		s.Expired, s.ExpiredAt, s.ExpiredReason = true, &at, l.Expired.Reason
	}
	return s
}

// Find returns the login named name, or nil.
func (r *Registry) Find(name string) *Login {
	for i := range r.Logins {
		if r.Logins[i].Name == name {
			return &r.Logins[i]
		}
	}
	return nil
}

// FindTeam returns the login for teamID, or nil.
func (r *Registry) FindTeam(teamID string) *Login {
	for i := range r.Logins {
		if r.Logins[i].TeamID == teamID {
			return &r.Logins[i]
		}
	}
	return nil
}

// Summaries lists every login without secrets, sorted by name.
func (r *Registry) Summaries() []Summary {
	out := make([]Summary, 0, len(r.Logins))
	for i := range r.Logins {
		out = append(out, r.Logins[i].Summary(r.Logins[i].Name == r.Active))
	}
	return out
}

// Resolve returns the login a command acts on: name, or the active login
// when name is empty.
func (r *Registry) Resolve(name string) (*Login, error) {
	if name == "" {
		if r.Active == "" {
			return nil, NoActiveLogin(len(r.Logins) > 0)
		}
		name = r.Active
	}
	l := r.Find(name)
	if l == nil {
		return nil, UnknownLogin(name)
	}
	return l, nil
}

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

// ValidUnjoinedRescan reports whether d is within the rescan period bounds.
func ValidUnjoinedRescan(d time.Duration) bool {
	return d >= MinUnjoinedRescan && d <= MaxUnjoinedRescan
}

// ValidName reports whether name may name a login.
func ValidName(name string) bool { return namePattern.MatchString(name) }

func encodeRegistry(r *Registry) ([]byte, error) {
	r.Version = registryVersion
	if r.Logins == nil {
		r.Logins = []Login{}
	}
	slices.SortFunc(r.Logins, func(a, b Login) int { return strings.Compare(a.Name, b.Name) })
	for i := range r.Logins {
		r.Logins[i].adoptHistory()
	}
	if err := r.validate(); err != nil {
		return nil, err
	}
	return json.Marshal(r)
}

func decodeRegistry(data []byte) (*Registry, error) {
	var r Registry
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return nil, fmt.Errorf("%w: %w", errMalformed, err)
	}
	if dec.More() {
		return nil, fmt.Errorf("%w: trailing data", errMalformed)
	}
	if r.Version != registryVersion {
		return nil, fmt.Errorf("%w: unsupported registry version %d", errMalformed, r.Version)
	}
	for i := range r.Logins {
		r.Logins[i].adoptHistory()
	}
	if err := r.validate(); err != nil {
		return nil, fmt.Errorf("%w: %w", errMalformed, err)
	}
	return &r, nil
}

func (r *Registry) validate() error {
	names := map[string]bool{}
	teams := map[string]bool{}
	for _, l := range r.Logins {
		switch {
		case !ValidName(l.Name):
			return fmt.Errorf("login name %q is invalid", l.Name)
		case names[l.Name]:
			return fmt.Errorf("login name %q appears twice", l.Name)
		case teams[l.TeamID]:
			return fmt.Errorf("team %s appears in two logins", l.TeamID)
		case l.Workspace == "" || l.TeamID == "" || l.UserID == "" || l.XOXC == "" || l.XOXD == "":
			return fmt.Errorf("login %q is incomplete", l.Name)
		case l.Generation == 0:
			return fmt.Errorf("login %q has generation 0", l.Name)
		case l.UnjoinedRescanSeconds != 0 && !ValidUnjoinedRescan(l.UnjoinedRescan()):
			return fmt.Errorf("login %q has an unjoined rescan period out of bounds", l.Name)
		case !ValidHistoryDays(l.HistoryDays):
			return fmt.Errorf("login %q has history days out of bounds", l.Name)
		case l.UnjoinedHistoryDays != nil && !ValidUnjoinedHistoryDays(*l.UnjoinedHistoryDays):
			return fmt.Errorf("login %q has unjoined history days out of bounds", l.Name)
		}
		if _, _, err := l.Consent.decode(); err != nil {
			return fmt.Errorf("login %q: %w", l.Name, err)
		}
		names[l.Name], teams[l.TeamID] = true, true
	}
	if r.Active != "" && !names[r.Active] {
		return errors.New("active login is not in the registry")
	}
	return nil
}
