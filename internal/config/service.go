package config

// StartStep is the next step for a CLI that finds no daemon. It is the one
// source for the daemon's start instruction; the install task replaces it
// with the platform's service command.
func StartStep() string {
	return "ask the human to start the daemon with `slack-cli daemon`; agents do not start it"
}

// RestartStep is the next step when the running daemon is unusable or of
// another protocol version.
func RestartStep() string {
	return "ask the human to restart the daemon: stop the running `slack-cli daemon`, then start it again"
}
