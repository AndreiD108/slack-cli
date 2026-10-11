package wire

import (
	"net/url"

	"github.com/AndreiD108/slack-cli/internal/slackref"
)

func setReference(v url.Values, r slackref.Identity) {
	setNonEmpty(v, "reference_workspace", r.Workspace)
	setNonEmpty(v, "reference_team", r.TeamID)
}

func parseReference(v url.Values) slackref.Identity {
	return slackref.Identity{Workspace: v.Get("reference_workspace"), TeamID: v.Get("reference_team")}
}
