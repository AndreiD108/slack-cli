package cli

import (
	"testing"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDraftConsentExceptionIsNarrow(t *testing.T) {
	root := NewRoot(Options{Deps: denyAllDependencies(t)})
	for _, path := range [][]string{{"drafts", "create"}, {"drafts", "edit"}, {"drafts", "delete"}} {
		cmd, _, err := root.Find(path)
		require.NoError(t, err)
		assert.False(t, command.IsMutation(cmd))
		assert.Nil(t, cmd.Flags().Lookup(command.ConsentFlag))
		assert.NotNil(t, cmd.Flags().Lookup("attempt-id"))
	}
	for _, path := range [][]string{{"messages", "send"}, {"messages", "reply"}, {"messages", "edit"}, {"messages", "delete"}, {"auth", "remove"}} {
		cmd, _, err := root.Find(path)
		require.NoError(t, err)
		assert.True(t, command.IsMutation(cmd))
		assert.NotNil(t, cmd.Flags().Lookup(command.ConsentFlag))
	}
}
