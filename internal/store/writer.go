package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ErrUnbound means no login is bound to the team, so nothing may write its rows.
var ErrUnbound = errors.New("no login is bound to this team")

// ErrStaleGeneration means the writer holds a session the registry replaced.
var ErrStaleGeneration = errors.New("write tagged with a replaced credential generation")

// Tx is one write transaction. It is valid only inside the Write callback.
type Tx struct {
	ctx             context.Context
	tx              *sql.Tx
	now             time.Time
	enqueued        bool
	coverageChanged bool
	journalChanged  bool
}

// SQL is the underlying transaction, for packages that own their own tables
// (coverage, the search index).
func (t *Tx) SQL() *sql.Tx { return t.tx }

// Context is the transaction's context.
func (t *Tx) Context() context.Context { return t.ctx }

// Now is the transaction's clock reading; every row it writes uses it.
func (t *Tx) Now() time.Time { return t.now }

func (t *Tx) exec(query string, args ...any) (sql.Result, error) {
	return t.tx.ExecContext(t.ctx, query, args...)
}

func (t *Tx) queryRow(query string, args ...any) *sql.Row {
	return t.tx.QueryRowContext(t.ctx, query, args...)
}

// TeamTx is a write transaction for one team's rows, admitted only when the
// writer's credential generation is the one bound to the team.
type TeamTx struct {
	*Tx
	team string
}

// Team is the team id every row of this transaction belongs to.
func (t *TeamTx) Team() string { return t.team }

// Scope names the team a writer acts for and the credential generation of
// the session that fetched the data.
type Scope struct {
	TeamID     string
	Generation uint64
}

// Write runs fn in the single write transaction slot and commits when fn
// returns nil. Never call Write from inside fn: the slot is held.
func (s *Store) Write(ctx context.Context, fn func(*Tx) error) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	sqlTx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin write: %w", err)
	}
	// Also on a panic in fn: an open transaction would hold the only writer.
	defer func() { _ = sqlTx.Rollback() }()
	t := &Tx{ctx: ctx, tx: sqlTx, now: s.now()}
	if err := fn(t); err != nil {
		return err
	}
	if err := sqlTx.Commit(); err != nil {
		return fmt.Errorf("commit write: %w", err)
	}
	if t.enqueued {
		s.signal()
	}
	if t.coverageChanged {
		s.coverage.fire()
	}
	if t.journalChanged {
		s.journal.fire()
	}
	return nil
}

// WriteTeam is Write for one team's rows. It rejects the write when the team
// is unbound or bound to another credential generation.
func (s *Store) WriteTeam(ctx context.Context, sc Scope, fn func(*TeamTx) error) error {
	return s.Write(ctx, func(t *Tx) error {
		var bound int64
		err := t.queryRow("SELECT generation FROM login_bindings WHERE team_id = ?", sc.TeamID).Scan(&bound)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("team %s: %w", sc.TeamID, ErrUnbound)
		}
		if err != nil {
			return fmt.Errorf("read binding: %w", err)
		}
		if uint64(bound) != sc.Generation {
			return fmt.Errorf("team %s: generation %d, bound %d: %w", sc.TeamID, sc.Generation, bound, ErrStaleGeneration)
		}
		return fn(&TeamTx{Tx: t, team: sc.TeamID})
	})
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullableJSON(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return string(b)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
