//go:build smoke && smoke_browser

package smoke

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/term"

	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

// TestNativeDraftComposer requires human inspection and sending in the native UI.
func TestNativeDraftComposer(t *testing.T) {
	require.True(t, term.IsTerminal(int(os.Stdin.Fd())), "native composer validation needs a human terminal")
	base := os.Getenv("SLACK_CLI_SMOKE_BROWSER_EVIDENCE")
	require.True(t, filepath.IsAbs(base), "set SLACK_CLI_SMOKE_BROWSER_EVIDENCE to an existing private directory outside Git")
	base, err := filepath.EvalSymlinks(base)
	require.NoError(t, err)
	repo, err := os.Getwd()
	require.NoError(t, err)
	for {
		if _, err := os.Stat(filepath.Join(repo, "go.mod")); err == nil {
			break
		}
		parent := filepath.Dir(repo)
		require.NotEqual(t, repo, parent, "run the test binary inside the repository")
		repo = parent
	}
	repo, err = filepath.EvalSymlinks(repo)
	require.NoError(t, err)
	rel, err := filepath.Rel(repo, base)
	require.NoError(t, err)
	require.True(t, rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)), "browser evidence must remain outside Git")

	l := harness.NewLane(t)
	evidence, err := os.MkdirTemp(base, "native-composer-")
	require.NoError(t, err)
	ch := publicationFixture(t, l, "native-composer")
	parent := l.Mutate("messages", "send", ch, "--text", "Synthetic native composer parent")["ts"].(string)
	input := bufio.NewReader(os.Stdin)
	for _, fixture := range []struct{ name, thread string }{{"channel", ""}, {"thread", parent}} {
		t.Logf("native composer case: %s", fixture.name)
		picture := writeFixture(t, t.TempDir(), "composer-preview.png", smokePNG(t))
		made := publicationDraft(t, l, ch, fixture.thread, "*Synthetic* <https://example.test/composer|formatted link>", picture)
		file := made.Draft.Files[0].ID
		for _, attached := range made.Draft.Files {
			info := composerFile(t, l, attached.ID)
			require.Empty(t, info.Shares.Public)
			require.Empty(t, info.Shares.Private)
		}
		url := fmt.Sprintf("https://%s/archives/%s", l.Workspace, ch)
		if fixture.thread != "" {
			url += "/p" + strings.ReplaceAll(fixture.thread, ".", "") + "?thread_ts=" + fixture.thread + "&cid=" + ch
		}
		before := filepath.Join(evidence, fixture.name+"-before.png")
		after := filepath.Join(evidence, fixture.name+"-after.png")
		record := map[string]any{
			"case": fixture.name, "conversation": ch, "thread_ts": fixture.thread,
			"draft_id": made.Draft.ID, "files": made.Draft.Files, "before": before, "after": after,
			"result": "pending",
		}
		writeComposerEvidence(t, evidence, fixture.name, record)
		fmt.Printf("\nOpen only this SmokeWorkspace fixture: %s\n", url)
		fmt.Printf("Confirm the native composer shows publication.txt and composer-preview.png, a visible image preview, and bold Synthetic plus the formatted link.\nFor a thread, keep Also send to channel selected. Do not send yet.\nSave a cropped, credential-free screenshot as %s\nType visible only when all checks pass; any other answer fails.\n", before)
		require.Equal(t, "visible", composerAnswer(t, input))
		checkComposerScreenshot(t, before)
		fmt.Printf("Send once with the native composer. Save a cropped screenshot of the resulting message as %s\nType sent after the message appears; do not use the CLI to send it.\n", after)
		require.Equal(t, "sent", composerAnswer(t, input))
		checkComposerScreenshot(t, after)

		var matches []slackapi.Message
		for _, message := range publicationHistory(t, l, ch, fixture.thread) {
			var body struct {
				Files []slackapi.FileObject `json:"files"`
			}
			require.NoError(t, json.Unmarshal(message.Raw, &body))
			for _, attached := range body.Files {
				if attached.ID == file {
					matches = append(matches, message)
				}
			}
		}
		require.Len(t, matches, 1, "native send must publish the original private file exactly once")
		checkDraftPublication(t, matches[0], made.Draft)
		for _, attached := range made.Draft.Files {
			info := composerFile(t, l, attached.ID)
			shared := false
			for _, share := range info.SharesIn(ch) {
				shared = shared || share.TS == matches[0].TS
			}
			require.True(t, shared, "file shares must identify the native message")
		}
		raw, err := l.SlackCall(t.Context(), "drafts.info", map[string]string{"draft_id": made.Draft.ID})
		require.NoError(t, err)
		var terminal slackapi.DraftReply
		require.NoError(t, json.Unmarshal(raw, &terminal))
		require.True(t, terminal.Draft.Sent)
		require.False(t, t.Failed())
		record["message_ts"] = matches[0].TS
		record["result"] = "passed"
		writeComposerEvidence(t, evidence, fixture.name, record)
	}
}

func composerFile(t *testing.T, l *harness.Lane, id string) slackapi.FileObject {
	t.Helper()
	raw, err := l.SlackCall(t.Context(), "files.info", map[string]string{"file": id})
	require.NoError(t, err)
	var info struct {
		File slackapi.FileObject `json:"file"`
	}
	require.NoError(t, json.Unmarshal(raw, &info))
	return info.File
}

func composerAnswer(t *testing.T, input *bufio.Reader) string {
	t.Helper()
	answer := make(chan string, 1)
	go func() {
		line, _ := input.ReadString('\n')
		answer <- strings.TrimSpace(line)
	}()
	timer := time.NewTimer(10 * time.Minute)
	defer timer.Stop()
	select {
	case line := <-answer:
		return line
	case <-timer.C:
		t.Fatal("human composer check timed out")
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	return ""
}

func checkComposerScreenshot(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, composerScreenshot(path), "save the cropped browser evidence as PNG")
}

func composerScreenshot(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = png.Decode(f)
	return err
}

func TestComposerEvidenceRequiresCompleteImage(t *testing.T) {
	var data bytes.Buffer
	require.NoError(t, png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 2, 2))))
	path := filepath.Join(t.TempDir(), "evidence.png")
	require.NoError(t, os.WriteFile(path, data.Bytes(), 0o600))
	require.NoError(t, composerScreenshot(path))
	truncated := data.Bytes()[:33]
	_, err := png.DecodeConfig(bytes.NewReader(truncated))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, truncated, 0o600))
	require.Error(t, composerScreenshot(path))
}

func writeComposerEvidence(t *testing.T, directory, name string, record map[string]any) {
	t.Helper()
	raw, err := json.MarshalIndent(record, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(directory, name+".json"), raw, 0o600))
}
