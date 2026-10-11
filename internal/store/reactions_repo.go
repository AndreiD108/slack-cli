package store

import "fmt"

// SetReactions replaces a snapshot by its pairwise differences. Unchanged
// pairs keep their identity; deleted messages keep no reactions.
func (t *TeamTx) SetReactions(conversation, ts string, reactions []Reaction) error {
	m, err := t.message(conversation, ts)
	if err != nil || m.Deleted {
		return err
	}
	rows, err := t.tx.QueryContext(t.ctx, "SELECT name, user_id FROM reactions WHERE team_id = ? AND conversation_id = ? AND ts = ? ORDER BY name, user_id", t.team, conversation, ts)
	if err != nil {
		return fmt.Errorf("read reaction snapshot: %w", err)
	}
	old := []Reaction{}
	for rows.Next() {
		var r Reaction
		if err := rows.Scan(&r.Name, &r.User); err != nil {
			_ = rows.Close()
			return err
		}
		old = append(old, r)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return err
	}
	desired := make(map[Reaction]bool, len(reactions))
	for _, r := range reactions {
		desired[r] = true
	}
	for _, r := range old {
		if !desired[r] {
			if _, err := t.RemoveReaction(conversation, ts, r.Name, r.User); err != nil {
				return err
			}
		}
	}
	for _, r := range reactions {
		if _, err := t.AddReaction(conversation, ts, r.Name, r.User); err != nil {
			return err
		}
	}
	return nil
}
