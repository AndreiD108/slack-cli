package failure

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExitCodesAreStable(t *testing.T) {
	want := map[Class]int{
		Internal: 1, Usage: 2, Auth: 3, Consent: 4, NotFound: 5,
		Conflict: 6, Remote: 7, Daemon: 8, Canceled: 130,
	}
	require.Len(t, Classes(), len(want))
	for _, c := range Classes() {
		assert.Equal(t, want[c], c.ExitCode(), c)
	}
	assert.Equal(t, 1, Class("bogus").ExitCode())
}

func TestNewRequiresNextStep(t *testing.T) {
	assert.Panics(t, func() { _ = New(Usage, "bad flag", "") })
	assert.NotPanics(t, func() { _ = New(Usage, "bad flag", "run `slack-cli --help`") })
}

func TestWriteShape(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, Write(&buf, New(Auth, "session expired", "slack-cli auth login <workspace>")))
	assert.JSONEq(t,
		`{"error":{"class":"auth","message":"session expired","next_step":"slack-cli auth login <workspace>"}}`,
		buf.String())
	assert.Contains(t, buf.String(), "<workspace>", "no HTML escaping")
	assert.Equal(t, 1, bytes.Count(buf.Bytes(), []byte("\n")))
	assert.True(t, bytes.HasSuffix(buf.Bytes(), []byte("\n")))
}

func TestWriteDetails(t *testing.T) {
	var buf bytes.Buffer
	err := New(NotFound, "no such channel", "slack-cli conversations list").
		WithDetails(map[string]any{"conversation": "C123"})
	require.NoError(t, Write(&buf, err))
	assert.JSONEq(t,
		`{"error":{"class":"not_found","message":"no such channel","next_step":"slack-cli conversations list","details":{"conversation":"C123"}}}`,
		buf.String())
}

func TestWriteDropsUnencodableDetailsButKeepsClass(t *testing.T) {
	var buf bytes.Buffer
	err := New(Remote, "x", "y").WithDetails(map[string]any{"bad": func() {}})
	require.NoError(t, Write(&buf, err))
	assert.JSONEq(t, `{"error":{"class":"remote","message":"x","next_step":"y"}}`, buf.String())
	assert.Equal(t, 7, ExitCode(err))
}

func TestFrom(t *testing.T) {
	inner := New(Conflict, "edited elsewhere", "re-read the message")
	assert.Same(t, inner, From(fmt.Errorf("context: %w", inner)))

	canceled := From(fmt.Errorf("read: %w", context.Canceled))
	assert.Equal(t, Canceled, canceled.Class)
	require.ErrorIs(t, canceled, context.Canceled)

	plain := errors.New("boom")
	internal := From(plain)
	assert.Equal(t, Internal, internal.Class)
	assert.NotEmpty(t, internal.NextStep)
	assert.Equal(t, "boom", internal.Details["cause"])
	assert.ErrorIs(t, internal, plain)
}

func TestExitCode(t *testing.T) {
	assert.Equal(t, 0, ExitCode(nil))
	assert.Equal(t, 4, ExitCode(New(Consent, "wrong code", "ask the human for the consent code")))
	assert.Equal(t, 1, ExitCode(errors.New("boom")))
}
