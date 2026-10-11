//go:build integration

package browser

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testBridge(t *testing.T) (*pipeBridge, *os.File, *os.File) {
	t.Helper()
	input, writer, err := os.Pipe()
	require.NoError(t, err)
	reader, output, err := os.Pipe()
	require.NoError(t, err)
	b, err := newPipeBridge(t.Context(), reader, writer)
	require.NoError(t, err)
	t.Cleanup(func() { b.close(); _ = input.Close(); _ = output.Close() })
	return b, input, output
}

func TestBridgeRequiresPrivateCapabilityAndRejectsOrigin(t *testing.T) {
	b, input, output := testBridge(t)
	u, err := url.Parse(b.url)
	require.NoError(t, err)
	for _, path := range []string{"/json/version", "/wrong-key", u.Path} {
		target := "http://" + u.Host + path
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
		require.NoError(t, err)
		if path == u.Path {
			req.Header.Set("Origin", "https://untrusted.example")
		}
		response, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		assert.Equal(t, http.StatusNotFound, response.StatusCode)
		_ = response.Body.Close()
	}
	assert.False(t, b.claimed.Load())
	c, _, err := websocket.Dial(t.Context(), b.url, nil)
	require.NoError(t, err)
	defer func() { _ = c.CloseNow() }()
	require.NoError(t, c.Write(t.Context(), websocket.MessageText, []byte(`{"id":1}`)))
	line, err := bufio.NewReader(input).ReadBytes(0)
	require.NoError(t, err)
	assert.Equal(t, "{\"id\":1}\x00", string(line))
	_, err = output.Write([]byte("{\"id\":1,\"result\":{}}\x00"))
	require.NoError(t, err)
	_, reply, err := c.Read(t.Context())
	require.NoError(t, err)
	assert.JSONEq(t, `{"id":1,"result":{}}`, string(reply))
	_, _, err = websocket.Dial(t.Context(), b.url, nil)
	require.Error(t, err, "listener closes after the owner connects")
	b.close()
	_, _, err = c.Read(t.Context())
	require.Error(t, err, "shutdown closes hijacked connection")
	_, err = input.Read(make([]byte, 1))
	require.ErrorIs(t, err, io.EOF)
}

func TestBridgeAcceptsOnlyOneConcurrentOwner(t *testing.T) {
	b, input, _ := testBridge(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			<-start
			c, _, err := websocket.Dial(ctx, b.url, nil)
			if err != nil {
				return
			}
			defer func() { _ = c.CloseNow() }()
			_ = c.Write(ctx, websocket.MessageText, []byte("owner"))
			_, _, _ = c.Read(ctx)
		})
	}
	close(start)
	require.NoError(t, input.SetReadDeadline(time.Now().Add(3*time.Second)))
	data, err := io.ReadAll(input)
	require.NoError(t, err)
	wg.Wait()
	assert.Equal(t, 1, strings.Count(string(data), "owner\x00"))
}

func TestBrowserFlagsKeepSecurityDefaults(t *testing.T) {
	assert.Equal(t, []string{"--user-data-dir=/private/profile", "--no-first-run", "--no-default-browser-check", "--disable-background-mode", "https://example.test"}, interactiveArgs("/private/profile", "https://example.test"))
	assert.Equal(t, []string{"--user-data-dir=/private/profile", "--remote-debugging-pipe", "--no-first-run", "--no-default-browser-check", "about:blank"}, browserArgs("/private/profile", "about:blank"))
}
