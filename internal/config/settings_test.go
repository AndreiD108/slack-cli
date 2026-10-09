package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUploadLimit(t *testing.T) {
	for v, want := range map[string]int64{"": DefaultUploadLimit, "1": 1 << 20, "250": 250 << 20} {
		got, err := uploadLimit(func(string) string { return v })
		require.NoError(t, err, v)
		assert.Equal(t, want, got, v)
	}
	for _, v := range []string{"0", "-5", "1.5", "lots", "99999999"} {
		_, err := uploadLimit(func(string) string { return v })
		assert.Error(t, err, v)
	}
}
