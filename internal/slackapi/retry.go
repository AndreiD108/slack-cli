package slackapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	backoffBase       = time.Second
	defaultRetryAfter = 5 * time.Second
)

// do runs one method under the pace clock. Reads retry connection errors,
// 5xx, and 429; mutations get exactly one attempt.
func (c *Client) do(ctx context.Context, method string, mode Mode, params url.Values) (json.RawMessage, error) {
	if params.Has("token") {
		panic("slackapi: params must not carry the token")
	}
	attempts := 1
	if mode == Read {
		attempts = c.maxAttempts
	}
	backoffs := 0
	var last error
	for n := 1; n <= attempts; n++ {
		// Credentials resolve before admission so a slow source cannot send
		// beside a caller that claimed a later slot.
		s, err := c.creds.Session(ctx)
		if err != nil {
			return nil, fmt.Errorf("slackapi: %s: credentials: %w", method, err)
		}
		if g, ok := ctx.Value(pinKey{}).(uint64); ok && s.Generation != g {
			return nil, fmt.Errorf("slackapi: %s: %w", method, ErrSessionReplaced)
		}
		endpoint, err := c.endpoint(s, method)
		if err != nil {
			return nil, err
		}
		if err := c.pace.wait(ctx); err != nil {
			return nil, err
		}
		start := c.clock.Now()
		a := c.send(ctx, endpoint, s, method, params)
		c.log.Debug("slack request", "method", method, "attempt", n, "status", a.status,
			"duration_ms", c.clock.Now().Sub(start).Milliseconds())

		if a.err == nil && a.status == http.StatusOK {
			raw, err := decode(method, s, a.body)
			if slackErr, ok := errors.AsType[*SlackError](err); ok && slackErr.Code == "ratelimited" {
				a.status = http.StatusTooManyRequests
				a.limit = c.limit(method, a.retryAfter, a.hasRetry)
			} else if te, ok := errors.AsType[*TransportError](err); ok && mode == Mutation {
				return nil, &AmbiguousError{Method: method, Status: a.status, Err: te}
			} else {
				return raw, c.reportInvalid(err)
			}
		}

		switch {
		case a.err != nil:
			if ctxErr := ctx.Err(); ctxErr != nil {
				if mode == Mutation && a.wrote {
					return nil, &AmbiguousError{Method: method, Err: ctxErr}
				}
				return nil, ctxErr
			}
			if mode == Mutation {
				if a.wrote {
					return nil, &AmbiguousError{Method: method, Status: a.status, Err: a.err}
				}
				return nil, &TransportError{Method: method, Reason: "request was not sent", Err: a.err}
			}
			last = &TransportError{Method: method, Status: a.status, Reason: "connection failed", Err: a.err}

		case a.status == http.StatusTooManyRequests:
			limited := &RateLimitedError{Method: method, RetryAfter: a.limit}
			if mode == Mutation || a.limit > c.maxRetryWait {
				return nil, limited
			}
			last = limited
			continue // the pushed pace clock is the wait

		case mode == Mutation:
			// Slack answered with something other than a reply or a 429, so
			// whether it acted is unknown.
			return nil, &AmbiguousError{Method: method, Status: a.status}

		case a.status >= 500:
			last = &TransportError{Method: method, Status: a.status, Reason: "Slack server error"}

		default:
			return nil, &TransportError{Method: method, Status: a.status, Reason: "unexpected HTTP status"}
		}

		if n == attempts {
			break
		}
		backoffs++
		delay := c.jitter(min(backoffBase<<min(backoffs-1, 10), c.maxRetryWait))
		c.log.Info("retrying slack read", "method", method, "attempt", n, "delay_ms", delay.Milliseconds(), "error", last)
		if err := sleep(ctx, c.clock, delay); err != nil {
			return nil, err
		}
	}
	return nil, last
}

// limit pushes the shared pace clock by Retry-After, or the default when
// Slack sent none, and returns the wait applied.
func (c *Client) limit(method string, retryAfter time.Duration, has bool) time.Duration {
	if !has {
		retryAfter = defaultRetryAfter
	}
	c.pace.push(retryAfter)
	c.log.Warn("slack rate limited", "method", method, "retry_after_s", retryAfter.Seconds())
	return retryAfter
}

// parseRetryAfter reads delta-seconds or an HTTP date.
func parseRetryAfter(v string, now time.Time) (time.Duration, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, false
	}
	if secs, err := strconv.ParseInt(v, 10, 64); err == nil {
		if secs < 0 || secs > int64(24*time.Hour/time.Second) {
			return 0, false
		}
		return time.Duration(secs) * time.Second, true
	}
	if at, err := http.ParseTime(v); err == nil {
		return max(at.Sub(now), 0), true
	}
	return 0, false
}

func halfJitter(d time.Duration) time.Duration {
	if d <= 1 {
		return d
	}
	return d/2 + rand.N(d/2+1)
}

// withWroteTrace sets wrote once request headers start going out, the
// earliest point at which Slack could act on a mutation.
func withWroteTrace(ctx context.Context, wrote *atomic.Bool) context.Context {
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteHeaders: func() { wrote.Store(true) },
	})
}

type pinKey struct{}

// PinGeneration makes every request under ctx refuse to send with any
// session but generation g, failing with ErrSessionReplaced instead.
func PinGeneration(ctx context.Context, g uint64) context.Context {
	return context.WithValue(ctx, pinKey{}, g)
}
