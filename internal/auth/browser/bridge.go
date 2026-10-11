package browser

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// pipeBridge gives chromedp one capability-authenticated connection to Chrome's private pipe.
// Chrome itself opens no debugging listener; the capability exists only in this process's memory.
type pipeBridge struct {
	url            string
	server         *http.Server
	listener       net.Listener
	cancel         context.CancelFunc
	reader, writer *os.File
	mu             sync.Mutex
	conn           *websocket.Conn
	claimed        atomic.Bool
	done           chan struct{}
}

func newPipeBridge(parent context.Context, reader, writer *os.File) (*pipeBridge, error) {
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return nil, errBrowser
	}
	path := "/" + hex.EncodeToString(key[:])
	listener, err := (&net.ListenConfig{}).Listen(parent, "tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, errBrowser
	}
	ctx, cancel := context.WithCancel(parent)
	b := &pipeBridge{url: "ws://" + listener.Addr().String() + path, listener: listener, cancel: cancel, reader: reader, writer: writer, done: make(chan struct{})}
	b.server = &http.Server{ReadHeaderTimeout: 2 * time.Second, MaxHeaderBytes: 4096, ErrorLog: log.New(io.Discard, "", 0)}
	b.server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Origin") != "" || r.URL.RawQuery != "" || subtle.ConstantTimeCompare([]byte(r.URL.EscapedPath()), []byte(path)) != 1 {
			http.NotFound(w, r)
			return
		}
		c, e := websocket.Accept(w, r, nil)
		if e != nil {
			return
		}
		defer func() { _ = c.CloseNow() }()
		if !b.claimed.CompareAndSwap(false, true) {
			return
		}
		b.mu.Lock()
		b.conn = c
		b.mu.Unlock()
		defer close(b.done)
		_ = listener.Close()
		c.SetReadLimit(16 << 20)
		stop := context.AfterFunc(ctx, func() { _ = c.CloseNow(); _ = reader.Close(); _ = writer.Close() })
		defer stop()
		defer cancel()
		pipeDone := make(chan struct{})
		go func() {
			defer close(pipeDone)
			defer func() { _ = c.CloseNow() }()
			input := bufio.NewReader(reader)
			for {
				data, e := input.ReadBytes(0)
				if e != nil {
					return
				}
				if e = c.Write(ctx, websocket.MessageText, data[:len(data)-1]); e != nil {
					return
				}
			}
		}()
		for {
			_, data, e := c.Read(ctx)
			if e != nil {
				break
			}
			if _, e = writer.Write(append(data, 0)); e != nil {
				break
			}
		}
		_ = reader.Close()
		_ = writer.Close()
		<-pipeDone
	})
	go func() { _ = b.server.Serve(listener) }()
	return b, nil
}

func (b *pipeBridge) close() {
	b.cancel()
	_ = b.server.Close()
	_ = b.reader.Close()
	_ = b.writer.Close()
	b.mu.Lock()
	if b.conn != nil {
		_ = b.conn.CloseNow()
	}
	b.mu.Unlock()
	if b.claimed.Load() {
		<-b.done
	}
}
