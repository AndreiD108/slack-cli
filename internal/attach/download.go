package attach

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

// Target is where a download goes and what Slack says the file is.
type Target struct {
	URL      string
	Out      string // absolute: a file to create, or an existing directory
	ID       string
	Name     string
	Mimetype string
	Size     int64 // Slack's byte count; 0 when unknown
}

// Save downloads t.URL to t.Out, or to t.Name inside t.Out when it is a
// directory. The body goes to a temp file beside the target and takes the
// target's name only when complete; an existing target is never replaced.
// A sign-in page instead of the file is slackapi.ErrLoginPage.
func Save(ctx context.Context, c *slackapi.Client, t Target) (path string, bytesWritten int64, err error) {
	path, err = outPath(t)
	if err != nil {
		return "", 0, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".slack-cli-download-*")
	if err != nil {
		return "", 0, failure.New(failure.Usage, fmt.Sprintf("cannot write in %s: %v", filepath.Dir(path), pathError(err)),
			"pass --out in a directory you can write to")
	}
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
	}()
	head := &prefix{max: 1024}
	d, err := c.Download(ctx, t.URL, io.MultiWriter(tmp, head))
	if err != nil {
		return "", 0, err
	}
	if loginPage(d.ContentType, head.buf.Bytes(), t, d.Bytes) {
		return "", 0, slackapi.ErrLoginPage
	}
	if err := tmp.Sync(); err != nil {
		return "", 0, err
	}
	if err := tmp.Close(); err != nil {
		return "", 0, err
	}
	if err := os.Link(tmp.Name(), path); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return "", 0, exists(path)
		}
		return "", 0, fmt.Errorf("move download into place: %w", err)
	}
	return path, d.Bytes, nil
}

// outPath resolves t.Out to the file to create.
func outPath(t Target) (string, error) {
	if !filepath.IsAbs(t.Out) {
		return "", failure.New(failure.Usage, fmt.Sprintf("--out %q is not absolute", t.Out),
			"the CLI and daemon builds may differ; rerun with the installed slack-cli")
	}
	path := t.Out
	if st, err := os.Stat(path); err == nil && st.IsDir() {
		path = filepath.Join(path, safeName(t.Name, t.ID))
	}
	if _, err := os.Lstat(path); err == nil {
		return "", exists(path)
	}
	if st, err := os.Stat(filepath.Dir(path)); err != nil || !st.IsDir() {
		return "", failure.New(failure.Usage, fmt.Sprintf("--out directory %s does not exist", filepath.Dir(path)),
			"create the directory first, or pass an existing one")
	}
	return path, nil
}

func exists(path string) error {
	return failure.New(failure.Conflict, fmt.Sprintf("%s already exists; downloads never replace a file", path),
		"pass another --out path, or remove the file first")
}

// safeName is a Slack file name usable as one path element; id when none.
func safeName(name, id string) string {
	name = strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == 0 {
			return '_'
		}
		return r
	}, name)
	if name == "" || name == "." || name == ".." {
		return id
	}
	return name
}

// loginPage reports a body that is Slack's sign-in page rather than the
// file: an HTML page whose length is not the file's. With no known size, an
// HTML page only counts when the file is not HTML itself.
func loginPage(contentType string, head []byte, t Target, written int64) bool {
	h := bytes.ToLower(bytes.TrimLeft(head, " \t\r\n\ufeff"))
	html := strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), "text/html") ||
		bytes.HasPrefix(h, []byte("<!doctype html")) || bytes.HasPrefix(h, []byte("<html"))
	switch {
	case !html:
		return false
	case t.Size > 0:
		return written != t.Size
	}
	return !strings.Contains(strings.ToLower(t.Mimetype), "html")
}

// prefix keeps the first max bytes written to it.
type prefix struct {
	buf bytes.Buffer
	max int
}

func (p *prefix) Write(b []byte) (int, error) {
	if room := p.max - p.buf.Len(); room > 0 {
		p.buf.Write(b[:min(room, len(b))])
	}
	return len(b), nil
}
