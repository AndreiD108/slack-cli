package fakeslack

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// SimFile is one file of a Workspace. The workspace sets the URLs.
type SimFile struct {
	ID       string
	Name     string
	Title    string
	Mimetype string
	Data     []byte

	URLPrivate  string
	URLDownload string
}

func (f SimFile) object() map[string]any {
	return map[string]any{
		"id": f.ID, "name": f.Name, "title": f.Title, "mimetype": f.Mimetype, "size": len(f.Data),
		"url_private": f.URLPrivate, "url_private_download": f.URLDownload,
	}
}

// Download faults for BreakDownloads.
const (
	DownloadLoginPage = "login_page" // 200 with Slack's sign-in HTML
	DownloadRedirect  = "redirect"   // 302 to the sign-in page
)

type fileState struct {
	base       string
	seq        int
	pending    map[string]*SimFile // uploaded or awaiting bytes, not shared
	lengths    map[string]int
	shared     map[string]*sharedFile
	shareDelay int
	shareOnly  int
	fault      string
}

type sharedFile struct {
	SimFile
	channel, ts, threadTS string
	public                bool
	infoCalls             int
}

// DelayShares makes files.info show a file's share only from its n+1-th
// call, as Slack completes shares after answering the upload.
func (w *Workspace) DelayShares(n int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.files.shareDelay = n
}

// ShareOnly makes files.completeUploadExternal share, and name in its
// reply, only the first n files it is given (0 undoes).
func (w *Workspace) ShareOnly(n int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.files.shareOnly = n
}

// BreakDownloads makes every file download answer with fault ("" undoes).
func (w *Workspace) BreakDownloads(fault string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.files.fault = fault
}

// ServeFiles answers files.getUploadURLExternal, the upload URLs (bearer
// token required), files.completeUploadExternal (shares the files as one
// message), files.info, and downloads (bearer token and d cookie required,
// else a redirect to sign-in), from w.
func (s *Server) ServeFiles(w *Workspace) {
	w.mu.Lock()
	w.files.base = s.URL
	w.files.pending, w.files.lengths, w.files.shared = map[string]*SimFile{}, map[string]int{}, map[string]*sharedFile{}
	w.mu.Unlock()
	s.Handle("files.getUploadURLExternal", w.locked(w.uploadURL))
	s.Handle("files.completeUploadExternal", w.locked(w.completeUpload))
	s.Handle("files.info", w.locked(w.fileInfo))
	s.Handle("files.share", w.locked(w.publishNativeDraft))
	s.HandleRaw("/upload/v1/", "files.upload_bytes", func(rw http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !s.bearerOK(r) {
			http.Error(rw, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.receive(rw, r)
	})
	s.HandleRaw("/files-pri/", "files.download", func(rw http.ResponseWriter, r *http.Request) {
		if !s.bearerOK(r) || !s.cookieOK(r) {
			http.Redirect(rw, r, "/?redir=%2Ffiles-pri", http.StatusFound)
			return
		}
		w.serveFile(rw, r)
	})
}

func (w *Workspace) uploadURL(r Request) any {
	length, err := strconv.Atoi(r.Form.Get("length"))
	if r.Form.Get("filename") == "" || err != nil || length <= 0 {
		return map[string]any{"ok": false, "error": "invalid_arguments"}
	}
	w.files.seq++
	id := fmt.Sprintf("F%07d", w.files.seq)
	w.files.pending[id] = &SimFile{ID: id, Name: r.Form.Get("filename")}
	w.files.lengths[id] = length
	return map[string]any{"ok": true, "upload_url": w.files.base + "/upload/v1/" + id, "file_id": id}
}

func (w *Workspace) receive(rw http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/upload/v1/")
	part, _, err := r.FormFile("file")
	if err != nil {
		http.Error(rw, "no file field", http.StatusBadRequest)
		return
	}
	data, err := io.ReadAll(part)
	if err != nil {
		http.Error(rw, "read failed", http.StatusBadRequest)
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	f, ok := w.files.pending[id]
	if !ok || len(data) != w.files.lengths[id] {
		http.Error(rw, "unknown upload or wrong length", http.StatusBadRequest)
		return
	}
	f.Data = data
	_, _ = fmt.Fprintf(rw, "OK - %d", len(data))
}

func (w *Workspace) completeUpload(r Request) any {
	var files []struct {
		ID    string `json:"id"`
		Title string `json:"title"`
	}
	if err := json.Unmarshal([]byte(r.Form.Get("files")), &files); err != nil || len(files) == 0 {
		return map[string]any{"ok": false, "error": "invalid_arguments"}
	}
	if n := w.files.shareOnly; n > 0 && len(files) > n {
		files = files[:n]
	}
	private := !r.Form.Has("channel_id")
	c := w.find(r.Form.Get("channel_id"))
	switch {
	case private:
	case c == nil || !c.visible():
		return map[string]any{"ok": false, "error": "channel_not_found"}
	case !c.member():
		return map[string]any{"ok": false, "error": "not_in_channel"}
	}
	m := SimMessage{TS: w.now(), User: w.UserID, Text: escapes.Replace(r.Form.Get("initial_comment"))}
	for _, ref := range files {
		f, ok := w.files.pending[ref.ID]
		if !ok || f.Data == nil {
			return map[string]any{"ok": false, "error": "file_not_found"}
		}
		f.Title = ref.Title
		if f.Title == "" {
			f.Title = f.Name
		}
		f.Mimetype = http.DetectContentType(f.Data)
		path := fmt.Sprintf("/files-pri/%s-%s/", w.TeamID, f.ID)
		f.URLPrivate, f.URLDownload = w.files.base+path+f.Name, w.files.base+path+"download/"+f.Name
		m.Files = append(m.Files, *f)
	}
	thread := r.Form.Get("thread_ts")
	if private {
		// Completion without a destination leaves the file unpublished.
	} else if thread == "" {
		c.messages = append(c.messages, &simMsg{SimMessage: m})
	} else {
		i := slices.IndexFunc(c.messages, func(p *simMsg) bool { return p.TS == thread })
		if i < 0 {
			return map[string]any{"ok": false, "error": "thread_not_found"}
		}
		c.messages[i].replies = append(c.messages[i].replies, m)
	}
	out := make([]any, len(m.Files))
	for i, f := range m.Files {
		delete(w.files.pending, f.ID)
		stored := &sharedFile{SimFile: f}
		if !private {
			stored.channel, stored.ts, stored.threadTS, stored.public = c.ID, m.TS, thread, c.Kind == "channel"
		}
		w.files.shared[f.ID] = stored
		o := f.object()
		o["shares"] = map[string]any{}
		out[i] = o
	}
	return map[string]any{"ok": true, "files": out}
}

func (w *Workspace) fileInfo(r Request) any {
	f, ok := w.files.shared[r.Form.Get("file")]
	if !ok {
		return map[string]any{"ok": false, "error": "file_not_found"}
	}
	f.infoCalls++
	o := f.object()
	o["shares"] = map[string]any{}
	if f.channel != "" && f.infoCalls > w.files.shareDelay {
		share := map[string]any{"ts": f.ts}
		if f.threadTS != "" {
			share["thread_ts"] = f.threadTS
		}
		kind := "private"
		if f.public {
			kind = "public"
		}
		o["shares"] = map[string]any{kind: map[string]any{f.channel: []any{share}}}
	}
	return map[string]any{"ok": true, "file": o}
}

func (w *Workspace) serveFile(rw http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch w.files.fault {
	case DownloadLoginPage:
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(rw, "<!DOCTYPE html><html><head><title>Sign in | Slack</title></head><body></body></html>")
		return
	case DownloadRedirect:
		http.Redirect(rw, r, "/?redir=%2Ffiles-pri", http.StatusFound)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/files-pri/"+w.TeamID+"-")
	id, _, _ := strings.Cut(rest, "/")
	f, ok := w.files.shared[id]
	if !ok {
		http.NotFound(rw, r)
		return
	}
	rw.Header().Set("Content-Type", f.Mimetype)
	_, _ = rw.Write(f.Data)
}
