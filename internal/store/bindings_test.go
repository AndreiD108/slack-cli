package store

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWriteTeamRejectsOtherGenerations(t *testing.T) {
	s := openTest(t)
	err := s.WriteTeam(t.Context(), Scope{TeamID: "T1", Generation: 1}, func(*TeamTx) error { return nil })
	require.ErrorIs(t, err, ErrUnbound)

	bind(t, s, "T1", 5)
	for _, gen := range []uint64{4, 6} {
		err := s.WriteTeam(t.Context(), Scope{TeamID: "T1", Generation: gen}, func(tx *TeamTx) error {
			return tx.UpsertUser(User{ID: "U9"})
		})
		require.ErrorIs(t, err, ErrStaleGeneration, "generation %d", gen)
	}
	assert.Zero(t, count(t, s, "SELECT COUNT(*) FROM users"))
	write(t, s, Scope{TeamID: "T1", Generation: 5}, func(tx *TeamTx) error { return tx.UpsertUser(User{ID: "U9"}) })

	// A re-login of the same user moves the binding; the old generation is out.
	bind(t, s, "T1", 7)
	err = s.WriteTeam(t.Context(), Scope{TeamID: "T1", Generation: 5}, func(*TeamTx) error { return nil })
	require.ErrorIs(t, err, ErrStaleGeneration)
}

func TestBindRefusesSecondUser(t *testing.T) {
	s := openTest(t)
	bind(t, s, "T1", 1)
	err := s.Bind(t.Context(), Binding{TeamID: "T1", Host: "t1.slack.com", Login: "other", UserID: "U2", Generation: 9})
	var conflict *BindingConflictError
	require.ErrorAs(t, err, &conflict)
	assert.Equal(t, "U1", conflict.BoundUserID)
	assert.Equal(t, "l-T1", conflict.BoundLogin)
	assert.Equal(t, "U2", conflict.UserID)
	// Nothing moved: the old generation still writes.
	write(t, s, Scope{TeamID: "T1", Generation: 1}, func(*TeamTx) error { return nil })

	// The same user under a new login name takes the binding over.
	require.NoError(t, s.Bind(t.Context(), Binding{TeamID: "T1", Host: "t1.slack.com", Login: "renamed", UserID: "U1", Generation: 2}))
	var login string
	require.NoError(t, s.Reader().QueryRowContext(t.Context(), "SELECT login FROM login_bindings WHERE team_id = 'T1'").Scan(&login))
	assert.Equal(t, "renamed", login)
}

// fill stores one row in every team table for team.
func fill(t *testing.T, s *Store, team string) {
	t.Helper()
	sc := bind(t, s, team, 1)
	write(t, s, sc, func(tx *TeamTx) error {
		if err := tx.UpsertConversation(Conversation{ID: "C1", Kind: KindChannel, Joined: true}); err != nil {
			return err
		}
		if err := tx.SetMembers("C1", []string{"U1", "U2"}); err != nil {
			return err
		}
		if err := tx.UpsertUser(User{ID: "U1", Name: "one"}); err != nil {
			return err
		}
		for _, ts := range []string{"1.000001", "1.000002"} {
			if _, err := tx.UpsertMessage(Message{Conversation: "C1", TS: ts, Text: "t"}); err != nil {
				return err
			}
		}
		if err := tx.SetReactions("C1", "1.000001", []Reaction{{"eyes", "U1"}}); err != nil {
			return err
		}
		if err := tx.SetFiles("C1", "1.000001", []File{{ID: "F1"}}); err != nil {
			return err
		}
		if err := tx.SetCheckpoint("", "users", "cursor"); err != nil {
			return err
		}
		for _, q := range []string{
			`INSERT INTO attempts (id,team_id,login,operation,target,state,created_at,updated_at)
				VALUES ('attempt-' || ?1,?1,'l','op','{}','reserved',0,0)`,
			`INSERT INTO saved_items (team_id,item_type,item_id,ts,state) VALUES (?,'message','C1','1.000001','in_progress')`,
			`INSERT INTO saved_deleted (team_id,item_type,item_id,date_updated,deleted_at) VALUES (?,'reminder','Sa1',1,0)`,
			`INSERT INTO sections_deleted (team_id,id,deleted_at) VALUES (?,'S9',0)`,
			`INSERT INTO read_markers (team_id,conversation_id,last_read,updated_at) VALUES (?,'C1','1.000001',0)`,
			`INSERT INTO sections (team_id,id,name,type) VALUES (?,'S1','s','standard')`,
			`INSERT INTO section_channels (team_id,section_id,conversation_id) VALUES (?,'S1','C1')`,
			`INSERT INTO drafts (team_id,user_id,id,version,observed_at,present,deleted,sent,data,files)
				VALUES (?,'U1','Dr1','1.000001',0,1,0,0,'','')`,
			`INSERT INTO draft_refreshes (team_id,user_id,state) VALUES (?,'U1','refreshing')`,
			`INSERT INTO personal_changes (team_id,resource,changed_at) VALUES (?,'drafts',0)`,
			`INSERT INTO inboxes (team_id,user_id,epoch,name,generation,acknowledged_sequence,start_sequence,start_json,event_types,created_at,updated_at)
				SELECT team_id,user_id,epoch,'test','g1',0,0,'{"mode":"now"}','["message_created"]',0,0
				FROM journal_scopes WHERE team_id = ?`,
			"INSERT INTO inbox_acknowledgements (team_id,user_id,name,generation,ack_generation,token) VALUES (?, 'U1', 'test', 'g1', 'a1', 'token')",
			"INSERT INTO gaps (team_id, scope, reason, opened_at) VALUES (?, 'feed', 'test', 0)",
			`INSERT INTO chunks (team_id, conversation_id, container, container_key, ordinal, conversation_kind, tier,
				ts_min, ts_max, text, token_count, hash) VALUES (?, 'C1', 'timeline', '1.000001', 0, 'channel', 'joined',
				'1.000001', '1.000001', 'needle', 1, 'h')`,
			`INSERT INTO chunk_messages (chunk_id, team_id, conversation_id, ts, revision)
				SELECT id, team_id, 'C1', '1.000001', 1 FROM chunks WHERE team_id = ?1`,
			"INSERT INTO chunk_users (chunk_id, team_id, user_id) SELECT id, team_id, 'U1' FROM chunks WHERE team_id = ?1",
			"INSERT INTO embed_backlog (team_id, chunk_id, hash, op, enqueued_at) VALUES (?, 1, 'h', 'add', 0)",
			"INSERT INTO chunker_versions (team_id, version) VALUES (?, 1)",
		} {
			if _, err := tx.SQL().ExecContext(tx.Context(), q, team); err != nil {
				return err
			}
		}
		return nil
	})
}

func TestEveryTableHasTeamID(t *testing.T) {
	s := openTest(t)
	rows, err := s.Reader().QueryContext(t.Context(), `SELECT m.name FROM sqlite_schema m
		WHERE m.type = 'table' AND m.name NOT IN ('schema_migrations', 'sqlite_sequence', 'archive')
		AND NOT EXISTS (SELECT 1 FROM pragma_table_info(m.name) c WHERE c.name = 'team_id')
		AND NOT EXISTS (SELECT 1 FROM sqlite_schema v WHERE v.sql LIKE 'CREATE VIRTUAL TABLE%'
			AND (m.name = v.name OR m.name LIKE v.name || '\_%' ESCAPE '\'))`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var missing []string
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		missing = append(missing, name)
	}
	require.NoError(t, rows.Err())
	assert.Empty(t, missing, "every table needs team_id so Purge covers it")
}

func TestPurgeRemovesOneTeamOnly(t *testing.T) {
	s := openTest(t)
	fill(t, s, "T1")
	fill(t, s, "T2")
	var tables []string
	require.NoError(t, s.Write(t.Context(), func(tx *Tx) error {
		var err error
		tables, err = teamTables(tx)
		return err
	}))
	for _, table := range tables {
		require.Positive(t, count(t, s, "SELECT COUNT(*) FROM "+table+" WHERE team_id = 'T1'"), "fill must cover %s", table)
	}

	deleted, err := s.Purge(t.Context(), "T1")
	require.NoError(t, err)
	assert.Equal(t, int64(2), deleted["messages"])
	assert.Equal(t, int64(1), deleted["login_bindings"])
	assert.Len(t, deleted, len(tables))
	for _, table := range tables {
		if table != "embed_backlog" {
			assert.Zero(t, count(t, s, "SELECT COUNT(*) FROM "+table+" WHERE team_id = 'T1'"), table)
		}
		assert.Positive(t, count(t, s, "SELECT COUNT(*) FROM "+table+" WHERE team_id = 'T2'"), table)
	}
	assert.Equal(t, 1, count(t, s, "SELECT COUNT(*) FROM embed_backlog WHERE team_id = 'T1' AND op = 'reset'"),
		"the purge leaves one reset so the vector copy drops the team")
	assert.Equal(t, 1, count(t, s, "SELECT COUNT(*) FROM embed_backlog WHERE team_id = 'T1'"))
	assert.Equal(t, 1, count(t, s, "SELECT COUNT(*) FROM chunks_fts_joined WHERE chunks_fts_joined MATCH 'needle'"),
		"T2's chunk is the only one left in the full-text index")
	err = s.WriteTeam(t.Context(), Scope{TeamID: "T1", Generation: 1}, func(*TeamTx) error { return nil })
	require.ErrorIs(t, err, ErrUnbound)

	// A purged team binds again for any user.
	require.NoError(t, s.Bind(t.Context(), Binding{TeamID: "T1", Host: "t1.slack.com", Login: "new", UserID: "U7", Generation: 3}))
}
