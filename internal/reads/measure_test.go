//go:build measure

package reads

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

func measureTeam(t *testing.T) string {
    t.Helper()
    team := os.Getenv("SLACK_CLI_MEASURE_TEAM")
    require.NotEmpty(t, team, "set SLACK_CLI_MEASURE_TEAM for the external archive copy")
    return team
}

// TestMeasureFields renders a history page per conversation from the live
// archive copy and prints bytes per field.
func TestMeasureFields(t *testing.T) {
	dir := filepath.Join(os.Getenv("HOME"), "tmp", "slack-cli-measure")
	st, err := store.Open(context.Background(), store.Options{Dir: dir})
	require.NoError(t, err)
	defer st.Close()
	ctx := context.Background()
	r := &Reader{Store: st}
	s := Scope{TeamID: measureTeam(t), Workspace: "example.slack.com"}
	rows, err := st.Reader().QueryContext(ctx, `SELECT conversation_id, COUNT(*) c FROM messages WHERE team_id = ? GROUP BY conversation_id ORDER BY c DESC LIMIT 12`, measureTeam(t))
	require.NoError(t, err)
	var convs []string
	for rows.Next() {
		var id string
		var n int
		require.NoError(t, rows.Scan(&id, &n))
		convs = append(convs, id)
	}
	rows.Close()
	total := map[string]int{}
	var all int
	for _, id := range convs {
		list, err := r.History(ctx, s, wire.HistoryQuery{Conversation: id, Limit: 20})
		require.NoError(t, err)
		per := map[string]int{}
		var sum int
		for _, m := range list.Items {
			b, _ := json.Marshal(m)
			sum += len(b)
			var fields map[string]json.RawMessage
			_ = json.Unmarshal(b, &fields)
			for k, v := range fields {
				per[k] += len(v)
				total[k] += len(v)
			}
		}
		all += sum
		fmt.Printf("%s: %d messages, %d bytes: %s\n", id, len(list.Items), sum, top(per))
	}
	fmt.Printf("TOTAL %d bytes: %s\n", all, top(total))
}

func top(m map[string]int) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return m[keys[i]] > m[keys[j]] })
	s := ""
	for _, k := range keys {
		s += fmt.Sprintf("%s=%d ", k, m[k])
	}
	return s
}
