package inbox

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

var webhookClient = &http.Client{
	Timeout:       requestTimeout,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Transport: &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			if strings.EqualFold(host, "localhost") {
				address = net.JoinHostPort("127.0.0.1", port)
			}
			d := net.Dialer{Timeout: requestTimeout}
			return d.DialContext(ctx, network, address)
		},
		TLSHandshakeTimeout: requestTimeout,
		IdleConnTimeout:     30 * time.Second,
	},
}

func postDelivery(ctx context.Context, url, bearer string, payload []byte, ack string, now func() time.Time) (string, time.Time) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return "invalid destination", time.Time{}
	}
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := webhookClient.Do(req)
	if err != nil {
		return "request failed or timed out", time.Time{}
	}
	defer func() { _ = resp.Body.Close() }()
	retry := retryAfterTime(resp.Header.Get("Retry-After"), now())
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Sprintf("HTTP %d", resp.StatusCode), retry
	}
	media, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		return "acknowledgement is not JSON", retry
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, (64<<10)+1))
	if err != nil || len(body) > 64<<10 {
		return "invalid acknowledgement", retry
	}
	var reply struct {
		AckCursor string `json:"ack_cursor"`
	}
	if json.Unmarshal(body, &reply) != nil || reply.AckCursor != ack {
		return "invalid acknowledgement", retry
	}
	return "", time.Time{}
}

func retryAfterTime(value string, now time.Time) time.Time {
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil && seconds >= 0 && seconds <= int64((1<<63-1)/time.Second) {
		return now.Add(time.Duration(seconds) * time.Second)
	}
	if at, err := http.ParseTime(value); err == nil && at.After(now) {
		return at
	}
	return time.Time{}
}
