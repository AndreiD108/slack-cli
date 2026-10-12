package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/AndreiD108/slack-cli/internal/failure"
)

// Manager applies login operations to the registry, each as one locked
// read-modify-write.
type Manager struct {
	store *Store
	now   func() time.Time
}

// NewManager builds a Manager over store.
func NewManager(store *Store) *Manager {
	return &Manager{store: store, now: time.Now}
}

// Store is the underlying store.
func (m *Manager) Store() *Store { return m.store }

// Load reads the registry.
func (m *Manager) Load(ctx context.Context) (*Registry, error) { return m.store.Load(ctx) }

// NewLogin is a validated browser session ready to store.
type NewLogin struct {
	Name, Workspace, TeamID, TeamName, UserID, UserName string
	XOXC, XOXD                                          string
	Consent                                             ConsentVerifier
	// HistoryDays bounds the first crawl; 0 keeps a replaced login's value
	// and gives a new login DefaultHistoryDays. The caller checks the bounds.
	HistoryDays int64
}

// PutResult reports a stored login.
type PutResult struct {
	Login    Summary
	Replaced bool   // an existing login's session was replaced
	Revision uint64 // registry revision after the write
}

// CheckPut returns the usage failure that would stop in from being stored:
// the registry holds one login per team and one user per team.
func CheckPut(r *Registry, in NewLogin) error {
	if held := r.FindTeam(in.TeamID); held != nil {
		if held.UserID != in.UserID {
			return failure.New(failure.Usage,
				fmt.Sprintf("workspace %s is stored as login %q for user %s; this session is user %s, and a workspace holds one user",
					held.Workspace, held.Name, held.UserID, in.UserID),
				fmt.Sprintf("ask the human whether to run `slack-cli auth remove %s` first, then log in again", held.Name))
		}
		if held.Name != in.Name {
			return failure.New(failure.Usage,
				fmt.Sprintf("workspace %s is already stored as login %q", held.Workspace, held.Name),
				fmt.Sprintf("rerun with --name %s to replace that login's session", held.Name))
		}
	}
	if named := r.Find(in.Name); named != nil && named.TeamID != in.TeamID {
		return failure.New(failure.Usage,
			fmt.Sprintf("login name %q already belongs to workspace %s", in.Name, named.Workspace),
			"rerun with another --name")
	}
	return nil
}

// Put stores a login, or replaces the session of the login with the same
// name and team, and makes it active. Every stored session gets the revision
// this write installs as its generation, so a generation is never reused,
// even by a login removed and created again. A replaced session clears any
// expiry; the consent verifier, sync settings, and history anchor are kept.
func (m *Manager) Put(ctx context.Context, in NewLogin) (PutResult, error) {
	var res PutResult
	reg, err := m.store.Update(ctx, func(r *Registry) error {
		if err := CheckPut(r, in); err != nil {
			return err
		}
		now := m.now().UTC()
		l := Login{
			Name: in.Name, Workspace: in.Workspace, TeamID: in.TeamID, TeamName: in.TeamName,
			UserID: in.UserID, UserName: in.UserName, XOXC: in.XOXC, XOXD: in.XOXD,
			Consent: in.Consent, Generation: r.Revision + 1, SyncEnabled: true, LoggedInAt: now,
			HistoryDays: in.HistoryDays, HistoryAnchorAt: now,
		}
		if l.HistoryDays == 0 {
			l.HistoryDays = DefaultHistoryDays
		}
		if old := r.Find(in.Name); old != nil {
			l.Consent = old.Consent
			l.SyncEnabled, l.UnjoinedRescanSeconds, l.HistoryAnchorAt = old.SyncEnabled, old.UnjoinedRescanSeconds, old.HistoryAnchorAt
			l.UnjoinedHistoryDays = old.UnjoinedHistoryDays
			if in.HistoryDays == 0 {
				l.HistoryDays = old.HistoryDays
			}
			*old = l
			res.Replaced = true
		} else {
			r.Logins = append(r.Logins, l)
		}
		r.Active = in.Name
		return nil
	})
	if err != nil {
		return PutResult{}, err
	}
	res.Login, res.Revision = reg.Find(in.Name).Summary(true), reg.Revision
	return res, nil
}

// Use makes name the active login.
func (m *Manager) Use(ctx context.Context, name string) (Summary, uint64, error) {
	return m.change(ctx, name, func(r *Registry, _ *Login) error {
		if r.Active == name {
			return ErrNoChange
		}
		r.Active = name
		return nil
	})
}

// SyncSettings are the per-login sync settings SetSync changes; a zero field
// keeps the stored value. The caller checks the bounds.
type SyncSettings struct {
	UnjoinedRescan time.Duration
	HistoryDays    int64
	// UnjoinedHistoryDays sets the unjoined override; ClearUnjoinedHistoryDays
	// removes it so unjoined channels inherit HistoryDays again.
	UnjoinedHistoryDays      *int64
	ClearUnjoinedHistoryDays bool
}

// SetSync turns synchronization of one login on or off and applies the
// non-zero settings.
func (m *Manager) SetSync(ctx context.Context, name string, enabled bool, set SyncSettings) (Summary, uint64, error) {
	return m.change(ctx, name, func(_ *Registry, l *Login) error {
		seconds, days, unjoined := l.UnjoinedRescanSeconds, l.HistoryDays, l.UnjoinedHistoryDays
		if set.UnjoinedRescan != 0 {
			seconds = int64(set.UnjoinedRescan / time.Second)
		}
		if set.HistoryDays != 0 {
			days = set.HistoryDays
		}
		switch {
		case set.ClearUnjoinedHistoryDays:
			unjoined = nil
		case set.UnjoinedHistoryDays != nil:
			v := *set.UnjoinedHistoryDays
			unjoined = &v
		}
		if l.SyncEnabled == enabled && l.UnjoinedRescanSeconds == seconds && l.HistoryDays == days &&
			sameDays(l.UnjoinedHistoryDays, unjoined) {
			return ErrNoChange
		}
		l.SyncEnabled, l.UnjoinedRescanSeconds, l.HistoryDays, l.UnjoinedHistoryDays = enabled, seconds, days, unjoined
		return nil
	})
}

func sameDays(a, b *int64) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

func (m *Manager) change(ctx context.Context, name string, fn func(*Registry, *Login) error) (Summary, uint64, error) {
	reg, err := m.store.Update(ctx, func(r *Registry) error {
		l, err := r.Resolve(name)
		if err != nil {
			return err
		}
		return fn(r, l)
	})
	if err != nil {
		return Summary{}, 0, err
	}
	l, err := reg.Resolve(name)
	if err != nil {
		return Summary{}, 0, err
	}
	return l.Summary(reg.Active == l.Name), reg.Revision, nil
}

// Remove deletes a login once authorize accepts it; authorize runs under
// the write lock, so it judges the login actually deleted. When no login is
// left active and exactly one remains, that one becomes active.
func (m *Manager) Remove(ctx context.Context, name string, authorize func(*Login) error) (Summary, uint64, error) {
	var removed Summary
	reg, err := m.store.Update(ctx, func(r *Registry) error {
		l := r.Find(name)
		if l == nil {
			return UnknownLogin(name)
		}
		if err := authorize(l); err != nil {
			return err
		}
		removed = l.Summary(r.Active == name)
		r.Logins = deleteLogin(r.Logins, name)
		if r.Active == name {
			r.Active = ""
		}
		if r.Active == "" && len(r.Logins) == 1 {
			r.Active = r.Logins[0].Name
		}
		return nil
	})
	if err != nil {
		return Summary{}, 0, err
	}
	return removed, reg.Revision, nil
}

func deleteLogin(logins []Login, name string) []Login {
	out := logins[:0]
	for _, l := range logins {
		if l.Name != name {
			out = append(out, l)
		}
	}
	return out
}

// MarkExpired records that Slack rejected generation of a login's session.
// It does nothing when the login is gone, already expired, or its session
// was replaced since that generation; it reports whether it wrote.
func (m *Manager) MarkExpired(ctx context.Context, name string, generation uint64, reason string) (bool, error) {
	marked := false
	_, err := m.store.Update(ctx, func(r *Registry) error {
		l := r.Find(name)
		if l == nil || l.Generation != generation || l.Expired != nil {
			return ErrNoChange
		}
		l.Expired = &Expiry{At: m.now().UTC(), Generation: generation, Reason: reason}
		marked = true
		return nil
	})
	return marked, err
}

// VerifyConsent checks code against l's verifier; a mismatch is class consent.
func VerifyConsent(l *Login, code string) error {
	err := l.Consent.Verify(code)
	if errors.Is(err, ErrConsentMismatch) {
		return failure.New(failure.Consent, fmt.Sprintf("the consent code does not match login %q", l.Name),
			fmt.Sprintf("ask the human for the consent code of login %q; never guess or reuse one from another login", l.Name)).
			WithDetails(map[string]any{"login": l.Name})
	}
	if err != nil {
		return failure.Wrap(failure.Auth, fmt.Sprintf("login %q has an unusable consent verifier", l.Name),
			LoginStep(l.Workspace), err)
	}
	return nil
}
