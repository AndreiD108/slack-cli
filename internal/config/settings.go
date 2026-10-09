package config

import (
	"fmt"
	"os"
	"strconv"

	"github.com/AndreiD108/slack-cli/internal/failure"
)

// EnvUploadLimit overrides the per-file upload cap, in MB, for the daemon.
const EnvUploadLimit = "SLACK_CLI_UPLOAD_LIMIT_MB"

// DefaultUploadLimit is the per-file upload cap without EnvUploadLimit.
const DefaultUploadLimit int64 = 100 << 20

// UploadLimit is the largest file, in bytes, the daemon uploads.
func UploadLimit() (int64, error) { return uploadLimit(os.Getenv) }

func uploadLimit(getenv func(string) string) (int64, error) {
	v := getenv(EnvUploadLimit)
	if v == "" {
		return DefaultUploadLimit, nil
	}
	mb, err := strconv.ParseInt(v, 10, 64)
	if err != nil || mb <= 0 || mb > 1<<20 {
		return 0, failure.New(failure.Usage, fmt.Sprintf("%s=%q is not a positive whole number of MB", EnvUploadLimit, v),
			fmt.Sprintf("set %s to a number such as 100 in the daemon's environment, or unset it for the default, then restart the daemon", EnvUploadLimit))
	}
	return mb << 20, nil
}
