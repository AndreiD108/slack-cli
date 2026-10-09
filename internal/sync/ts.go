package sync

import (
	"fmt"
	"strconv"
	"time"
)

// slackTS is t as a Slack timestamp at second precision.
func slackTS(t time.Time) string { return fmt.Sprintf("%010d.000000", t.Unix()) }

// tsSeconds is the whole-second part of a Slack timestamp; 0 when malformed.
func tsSeconds(ts string) int64 {
	whole := ts
	for i := range len(ts) {
		if ts[i] == '.' {
			whole = ts[:i]
			break
		}
	}
	n, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0
	}
	return n
}
