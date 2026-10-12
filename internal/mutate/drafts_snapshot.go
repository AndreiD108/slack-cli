package mutate

import (
	"context"
	"encoding/json"

	"github.com/AndreiD108/slack-cli/internal/store/attempts"

	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

func (m *Mutator) pinDraft(ctx context.Context, attempt string, d slackapi.Draft) error {
	raw, err := json.Marshal(d)
	if err != nil {
		return err
	}
	return m.Store.Write(ctx, func(tx *store.Tx) error { return attempts.SetAttemptSnapshot(tx, attempt, raw) })
}
