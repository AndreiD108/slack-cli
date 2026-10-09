package ceremony_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/auth/ceremony"
)

func TestNormalizeCookie(t *testing.T) {
	const want = "xoxd-Abc/def+ghi=jklmnop=="
	for _, raw := range []string{
		want,
		"  " + want + "\n",
		"d=" + want,
		"xoxd-Abc%2Fdef%2Bghi%3Djklmnop%3D%3D",
	} {
		got, err := ceremony.NormalizeCookie(raw)
		require.NoError(t, err, raw)
		assert.Equal(t, want, got, raw)
	}
	for _, raw := range []string{"", "xoxc-1234567890123456789", "xoxd-short", "xoxd-has space inside it", "xoxd-abc%zz-0123456789", "xoxd-a;b=c-0123456789"} {
		_, err := ceremony.NormalizeCookie(raw)
		assert.Error(t, err, raw)
	}
}
