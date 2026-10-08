package slackapi

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
)

// ResponseMetadata carries Slack's cursor; an empty NextCursor ends paging.
type ResponseMetadata struct {
	NextCursor string `json:"next_cursor"`
}

// Pages walks a cursor-paged method from cursor start. fetch returns one page
// and the next cursor; paging ends at an empty cursor, an error, or when the
// consumer stops. A cursor Slack already returned is an error, not a loop.
func Pages[P any](ctx context.Context, start string, fetch func(ctx context.Context, cursor string) (P, string, error)) iter.Seq2[P, error] {
	return func(yield func(P, error) bool) {
		seen := map[string]bool{}
		cursor := start
		for {
			page, next, err := fetch(ctx, cursor)
			if err != nil {
				var zero P
				yield(zero, err)
				return
			}
			if !yield(page, nil) || next == "" {
				return
			}
			if seen[next] {
				var zero P
				yield(zero, fmt.Errorf("slackapi: Slack returned cursor %q twice; paging stopped", next))
				return
			}
			seen[next] = true
			cursor = next
		}
	}
}

// withRaw decodes b into v through a method-free alias and keeps a copy of b,
// so callers can store fields the structs do not model.
func withRaw[T any](b []byte, v *T, raw *json.RawMessage) error {
	if err := json.Unmarshal(b, v); err != nil {
		return err
	}
	*raw = append(json.RawMessage(nil), b...)
	return nil
}
