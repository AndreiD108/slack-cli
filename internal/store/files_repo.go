package store

import (
	"context"
	"fmt"
)

// FileShare is one stored message sharing a file, with the file's metadata
// as that message carries it. DownloadURL is url_private_download from the
// message's file object, "" when Slack gave none.
type FileShare struct {
	Conversation string
	TS           string
	File         File
	DownloadURL  string
}

// FileShares returns every live stored message of team that shares file id,
// newest first; none is ErrNotFound.
func (s *Store) FileShares(ctx context.Context, team, id string) ([]FileShare, error) {
	rows, err := s.reader.QueryContext(ctx, `
		SELECT f.conversation_id, f.ts, f.name, f.title, f.mimetype, f.size, f.url_private, f.permalink,
			COALESCE((SELECT json_extract(j.value, '$.url_private_download') FROM json_each(m.files) j
				WHERE json_extract(j.value, '$.id') = f.id LIMIT 1), '')
		FROM files f JOIN messages m USING (team_id, conversation_id, ts)
		WHERE f.team_id = ? AND f.id = ? AND m.deleted = 0
		ORDER BY f.ts DESC`, team, id)
	if err != nil {
		return nil, fmt.Errorf("file shares: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []FileShare
	for rows.Next() {
		sh := FileShare{File: File{ID: id}}
		if err := rows.Scan(&sh.Conversation, &sh.TS, &sh.File.Name, &sh.File.Title, &sh.File.Mimetype, &sh.File.Size,
			&sh.File.URLPrivate, &sh.File.Permalink, &sh.DownloadURL); err != nil {
			return nil, fmt.Errorf("file shares: %w", err)
		}
		out = append(out, sh)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("file shares: %w", err)
	}
	if len(out) == 0 {
		return nil, ErrNotFound
	}
	return out, nil
}
