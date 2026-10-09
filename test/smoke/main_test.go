//go:build smoke

package smoke

import (
	"os"
	"testing"

	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

func TestMain(m *testing.M) {
	os.Exit(harness.Finish(m.Run()))
}
