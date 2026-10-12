package wire

import (
	"fmt"
	"net/url"
	"strconv"

	"github.com/AndreiD108/slack-cli/internal/failure"
)

// MaxLimit caps every read page.
const MaxLimit = 1000

// Default page sizes.
const (
	DefaultHistoryLimit   = 50
	DefaultRepliesLimit   = 100
	DefaultDirectoryLimit = 200
)

func setBool(v url.Values, key string, b *bool) {
	if b != nil {
		v.Set(key, strconv.FormatBool(*b))
	}
}

func setNonEmpty(v url.Values, key, value string) {
	if value != "" {
		v.Set(key, value)
	}
}

func parseBool(v url.Values, key string) (*bool, error) {
	s := v.Get(key)
	if s == "" {
		return nil, nil
	}
	b, err := strconv.ParseBool(s)
	if err != nil {
		return nil, queryError(key, s)
	}
	return &b, nil
}

// parseLimit reads limit, def when absent; 1..MaxLimit.
func parseLimit(v url.Values, def int) (int, error) {
	s := v.Get("limit")
	if s == "" {
		return def, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > MaxLimit {
		return 0, failure.New(failure.Usage, fmt.Sprintf("limit %q is out of bounds", s),
			fmt.Sprintf("pass --limit from 1 to %d", MaxLimit))
	}
	return n, nil
}

func setLimit(v url.Values, n int) {
	if n > 0 {
		v.Set("limit", strconv.Itoa(n))
	}
}

func queryError(key, value string) error {
	return failure.New(failure.Usage, fmt.Sprintf("query parameter %s=%q is invalid", key, value),
		"upgrade the CLI and daemon together, then rerun the command")
}

// parseContains reads the literal text filter; present but empty is usage.
func parseContains(v url.Values, command string) (string, error) {
	s := v.Get("contains")
	if v.Has("contains") && s == "" {
		return "", failure.New(failure.Usage, "--contains is empty",
			fmt.Sprintf("pass --contains with the text to match, or rerun `slack-cli %s` without it", command))
	}
	return s, nil
}

func required(v url.Values, key, command string) (string, error) {
	s := v.Get(key)
	if s == "" {
		return "", failure.New(failure.Usage, key+" is missing", fmt.Sprintf("run `slack-cli %s --help`", command))
	}
	return s, nil
}
