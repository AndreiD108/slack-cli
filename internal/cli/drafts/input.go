package drafts

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

type contentFlags struct {
	text, blocks  string
	files, titles []string
	bytes         int64
}

func (f *contentFlags) register(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.text, "text", "", "replace content with Slack mrkdwn; <@U123> mentions a member")
	cmd.Flags().StringVar(&f.blocks, "blocks", "", "replace content with a native rich_text JSON array from a file, or - for stdin")
	cmd.Flags().StringArrayVar(&f.files, "file", nil, "file to upload privately and attach; repeatable")
	cmd.Flags().StringArrayVar(&f.titles, "file-title", nil, "title of the --file at the same position; repeatable")
}

func (f *contentFlags) read(cmd *cobra.Command) (wire.DraftContent, error) {
	var out wire.DraftContent
	if cmd.Flags().Changed("text") {
		out.Text = &f.text
	}
	if cmd.Flags().Changed("blocks") {
		if out.Text != nil {
			return out, command.UsageError(cmd, "choose --text or --blocks, not both")
		}
		raw, err := readBlocks(cmd, f.blocks)
		if err != nil {
			return out, err
		}
		out.Blocks = raw
	}
	if len(f.titles) > len(f.files) {
		return out, command.UsageError(cmd, "pass at most one --file-title per --file")
	}
	out.FileTitles = f.titles
	for _, p := range f.files {
		abs, err := filepath.Abs(p)
		if err != nil {
			return out, command.UsageError(cmd, fmt.Sprintf("cannot resolve --file %s: %v", p, err))
		}
		out.Files = append(out.Files, abs)
		// Missing source files must not prevent replay of a completed attempt.
		if st, err := os.Stat(abs); err == nil {
			f.bytes += st.Size()
		}
	}
	return out, nil
}

func readBlocks(cmd *cobra.Command, path string) (json.RawMessage, error) {
	const maxBytes = 512 << 10
	reader := cmd.InOrStdin()
	if path != "-" {
		file, err := os.Open(path)
		if err != nil {
			return nil, command.UsageError(cmd, fmt.Sprintf("cannot read --blocks: %v", err))
		}
		defer func() { _ = file.Close() }()
		reader = file
	}
	raw, err := io.ReadAll(io.LimitReader(reader, maxBytes+1))
	if err != nil {
		return nil, command.UsageError(cmd, fmt.Sprintf("cannot read --blocks: %v", err))
	}
	if len(raw) > maxBytes {
		return nil, command.UsageError(cmd, "--blocks exceeds 512 KiB")
	}
	var blocks []struct {
		Type     string            `json:"type"`
		Elements []json.RawMessage `json:"elements"`
	}
	if json.Unmarshal(raw, &blocks) != nil || len(blocks) == 0 {
		return nil, command.UsageError(cmd, "--blocks needs a non-empty JSON array of native rich_text blocks")
	}
	for _, b := range blocks {
		if b.Type != "rich_text" || b.Elements == nil {
			return nil, command.UsageError(cmd, "--blocks needs native rich_text blocks; use --text for mrkdwn")
		}
	}
	return raw, nil
}

func versionFlag(cmd *cobra.Command, v string) error {
	if _, err := slackapi.DraftSuccessor(v); err != nil {
		return command.UsageError(cmd, "pass --version with the exact version from drafts get")
	}
	return nil
}
