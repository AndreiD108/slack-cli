package index

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/AndreiD108/slack-cli/internal/store"
)

// TestRandomChangesMatchRebuild applies random inserts, replies, edits,
// deletes, and user renames, and after every drain checks the incremental
// chunks against a from-scratch rebuild.
func TestRandomChangesMatchRebuild(t *testing.T) {
	defer func(n int) { pageSize = n }(pageSize)
	pageSize = 3
	for seed := range uint64(oracleSeeds) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			f := newFixture(t)
			s := &session{f: f, r: rand.New(rand.NewPCG(seed, 7)), live: map[string]store.Message{}}
			for range oracleRounds {
				f.write(func(tx *store.TeamTx) error {
					for range 1 + s.r.IntN(6) {
						if err := s.step(tx); err != nil {
							return err
						}
					}
					return nil
				})
				f.drain()
				f.requireCovered()
				for _, conv := range []string{"C1", "C2"} {
					f.requireMatchesRebuild(conv)
				}
			}
		})
	}
}

var oracleSeeds, oracleRounds = 20, 40

type session struct {
	f    *fixture
	r    *rand.Rand
	n    int
	live map[string]store.Message // conversation/ts → last written
}

func (s *session) step(tx *store.TeamTx) error {
	s.n++
	conv := []string{"C1", "C2"}[s.r.IntN(2)]
	at := ts(1 + s.r.IntN(400))
	if _, taken := s.live[conv+"/"+at]; taken {
		return nil
	}
	switch op := s.r.IntN(11); {
	case op == 10:
		u := []string{"U1", "U2", "U3"}[s.r.IntN(3)]
		return tx.UpsertUser(store.User{ID: u, Name: u, DisplayName: fmt.Sprintf("%s %s", u, words(s.r.IntN(30)))})
	case op < 4 || len(s.live) == 0:
		m := post(conv, at, []string{"U1", "U2", "U3"}[s.r.IntN(3)], s.text())
		s.live[conv+"/"+at] = m
		_, err := tx.WriteMessage(m, nil, nil)
		return err
	case op < 6:
		parent, ok := s.pick(func(m store.Message) bool {
			return m.Conversation == conv && m.TS < at && (m.ThreadTS == "" || m.ThreadTS == m.TS)
		})
		if !ok {
			return nil
		}
		m := reply(conv, parent.TS, at, "U2", s.text())
		s.live[conv+"/"+at] = m
		if _, err := tx.WriteMessage(m, nil, nil); err != nil {
			return err
		}
		parent.ThreadTS = parent.TS
		s.live[conv+"/"+parent.TS] = parent
		_, err := tx.NoteReply(conv, parent.TS, at)
		return err
	case op < 8:
		m, ok := s.pick(func(store.Message) bool { return true })
		if !ok {
			return nil
		}
		m.Text = s.text()
		m.EditedTS = fmt.Sprintf("1800000000.%06d", s.n)
		s.live[m.Conversation+"/"+m.TS] = m
		_, err := tx.UpsertMessage(m)
		return err
	default:
		m, ok := s.pick(func(store.Message) bool { return true })
		if !ok {
			return nil
		}
		delete(s.live, m.Conversation+"/"+m.TS)
		_, err := tx.DeleteMessage(m.Conversation, m.TS, "")
		return err
	}
}

// text is mostly short, sometimes chunk-sized, rarely above the split size.
func (s *session) text() string {
	n := 1 + s.r.IntN(60)
	switch p := s.r.IntN(20); {
	case p == 0:
		n = 460 + s.r.IntN(300)
	case p < 5:
		n = 100 + s.r.IntN(250)
	}
	if s.r.IntN(4) == 0 {
		return fmt.Sprintf("m%d <@U%d> %s", s.n, 1+s.r.IntN(3), words(n))
	}
	return fmt.Sprintf("m%d %s", s.n, words(n))
}

func (s *session) pick(ok func(store.Message) bool) (store.Message, bool) {
	keys := make([]string, 0, len(s.live))
	for k, m := range s.live {
		if ok(m) {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return store.Message{}, false
	}
	slices.Sort(keys)
	return s.live[keys[s.r.IntN(len(keys))]], true
}
