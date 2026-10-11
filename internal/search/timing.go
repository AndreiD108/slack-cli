package search

import (
	"context"
	"log/slog"
	"time"
)

type searchTiming struct {
	start, last time.Time
	stage       string
	mode        string
	attrs       []any
}

func (t *searchTiming) next(stage string) {
	now := time.Now()
	if t.stage != "" {
		t.attrs = append(t.attrs, t.stage+"_ms", float64(now.Sub(t.last).Microseconds())/1000)
	}
	t.stage, t.last = stage, now
}

func (t *searchTiming) finish(ctx context.Context, log *slog.Logger, err error) {
	if log == nil {
		return
	}
	stage := t.stage
	t.next("")
	elapsed := time.Since(t.start)
	attrs := append(t.attrs, "duration_ms", float64(elapsed.Microseconds())/1000,
		"mode", t.mode, "stage", stage, "failed", err != nil, "canceled", ctx.Err() != nil)
	level := slog.LevelDebug
	if elapsed >= 350*time.Millisecond || err != nil {
		level = slog.LevelInfo
	}
	log.Log(ctx, level, "search timing", attrs...)
}
