package harness

import (
	"context"
	"errors"
	"reflect"

	"github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/config"
)

// CheckRenewal checks live credential renewal and failed-cookie rollback on the isolated registry.
func (h *Harness) CheckRenewal(ctx context.Context) error {
	if err := h.RequireTeam(ctx); err != nil {
		return err
	}
	manager := auth.NewManager(auth.NewStore(auth.StoreOptions{Dir: h.Roots.Config}))
	before, err := manager.Load(ctx)
	if err != nil {
		return errors.New("cannot load isolated registry before renewal")
	}
	old, err := before.Resolve("")
	if err != nil {
		return errors.New("isolated login is missing before renewal")
	}
	result, err := runCLI(ctx, h.bin, h.cliEnv, "auth", "login", h.Workspace)
	if err != nil || result.Exit != 0 {
		return errors.New("renewal failed: " + h.describe(result, err))
	}
	after, err := manager.Load(ctx)
	if err != nil {
		return errors.New("cannot load isolated registry after renewal")
	}
	renewed, err := after.Resolve("")
	if err != nil {
		return errors.New("isolated login is missing after renewal")
	}
	if renewed.Generation <= old.Generation || renewed.TeamID != old.TeamID || renewed.UserID != old.UserID ||
		renewed.Consent != old.Consent || renewed.SyncEnabled != old.SyncEnabled || renewed.HistoryDays != old.HistoryDays ||
		!renewed.HistoryAnchorAt.Equal(old.HistoryAnchorAt) || renewed.UnjoinedRescanSeconds != old.UnjoinedRescanSeconds ||
		(renewed.UnjoinedHistoryDays == nil) != (old.UnjoinedHistoryDays == nil) ||
		renewed.History().EffectiveUnjoinedDays() != old.History().EffectiveUnjoinedDays() {
		return errors.New("renewal changed identity, consent, or sync/history settings")
	}
	invalid := h.Roots.Env(config.EnvSmokeXOXD+"=xoxd-synthetic-invalid-session", config.EnvSmokeConsent+"="+h.consent)
	result, err = runCLI(ctx, h.bin, invalid, "auth", "login", h.Workspace)
	if err != nil || result.Exit != 3 {
		return errors.New("invalid cookie did not return auth failure")
	}
	last, err := manager.Load(ctx)
	if err != nil {
		return errors.New("cannot load isolated registry after failed renewal")
	}
	if !reflect.DeepEqual(after, last) {
		return errors.New("failed renewal changed the working login")
	}
	return h.RequireTeam(ctx)
}
