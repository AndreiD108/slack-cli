package command

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseTime(t *testing.T) {
	cmd := &cobra.Command{Use: "history"}
	for _, tc := range []struct {
		value    string
		endOfDay bool
		want     string
	}{
		{"", false, ""},
		{"1712345678.123456", false, "1712345678.123456"},
		{"1712345678", false, "1712345678.000000"},
		{"1712345678.5", true, "1712345678.500000"},
		{"2024-04-05T19:34:38Z", false, "1712345678.000000"},
		{"2024-04-05T21:34:38.5+02:00", false, "1712345678.500000"},
		{"2024-04-05", false, "1712275200.000000"},
		{"2024-04-05", true, "1712361599.999999"},
	} {
		got, err := ParseTime(cmd, "since", tc.value, tc.endOfDay)
		require.NoError(t, err, tc.value)
		assert.Equal(t, tc.want, got, tc.value)
	}
	for _, bad := range []string{"171234567.8.9", "171234567.5", "1712345678.1234567"} {
		_, err := ParseTime(cmd, "since", bad, false)
		assert.Error(t, err, bad)
	}
}
