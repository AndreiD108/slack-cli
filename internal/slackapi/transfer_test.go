package slackapi

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUploadBytesSendsOneMultipartFile(t *testing.T) {
	var got struct {
		length   int64
		auth     string
		field    string
		filename string
		body     []byte
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.length, got.auth = r.ContentLength, r.Header.Get("Authorization")
		f, h, err := r.FormFile("file")
		if err == nil {
			got.field, got.filename = "file", h.Filename
			got.body, _ = io.ReadAll(f)
		}
		_, _ = io.WriteString(w, "OK - 5")
	}))
	t.Cleanup(srv.Close)
	s := testSession()
	c := New(Options{Credentials: staticCreds{s}, BaseURL: srv.URL, Interval: time.Millisecond})

	require.NoError(t, c.UploadBytes(t.Context(), srv.URL+"/upload/v1/F1", `a "b".txt`, strings.NewReader("hello"), 5))
	assert.Equal(t, "Bearer "+s.XOXC, got.auth)
	assert.Equal(t, "file", got.field)
	assert.Equal(t, "a _b_.txt", got.filename)
	assert.Equal(t, []byte("hello"), got.body)
	head, tail, _ := multipartFrame(`a "b".txt`)
	assert.Equal(t, int64(len(head)+5+len(tail)), got.length, "exact Content-Length, not chunked")
}

func TestTransfersRefusePinnedOtherGeneration(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	t.Cleanup(srv.Close)
	c := New(Options{Credentials: staticCreds{testSession()}, BaseURL: srv.URL, Interval: time.Millisecond})
	ctx := PinGeneration(t.Context(), testSession().Generation+1)
	err := c.UploadBytes(ctx, srv.URL+"/upload/v1/F1", "a.txt", strings.NewReader("x"), 1)
	require.ErrorIs(t, err, ErrSessionReplaced)
	_, err = c.Download(ctx, srv.URL+"/files-pri/x", &bytes.Buffer{})
	require.ErrorIs(t, err, ErrSessionReplaced)
	assert.Zero(t, hits)
}

func TestDownloadStatuses(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status == http.StatusFound {
			http.Redirect(w, r, "/signin", status)
			return
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, "body")
	}))
	t.Cleanup(srv.Close)
	c := New(Options{Credentials: staticCreds{testSession()}, BaseURL: srv.URL, Interval: time.Millisecond})
	for code, check := range map[int]func(error) bool{
		http.StatusFound: func(err error) bool { return errors.Is(err, ErrLoginPage) },
		http.StatusNotFound: func(err error) bool {
			se, ok := errors.AsType[*SlackError](err)
			return ok && se.Code == "file_not_found"
		},
		http.StatusForbidden: func(err error) bool {
			se, ok := errors.AsType[*SlackError](err)
			return ok && se.Code == "file_forbidden"
		},
		http.StatusBadGateway: func(err error) bool { _, ok := errors.AsType[*TransportError](err); return ok },
	} {
		status = code
		var buf bytes.Buffer
		_, err := c.Download(t.Context(), srv.URL+"/files-pri/x", &buf)
		assert.True(t, check(err), "%d: %v", code, err)
		assert.Zero(t, buf.Len(), "%d: nothing written", code)
	}
}
