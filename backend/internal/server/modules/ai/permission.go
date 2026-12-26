package ai

import (
	"context"

	"github.com/j0x3n/x-console/backend/internal/server/auth"
	"github.com/j0x3n/x-console/backend/internal/server/modules/ai/api"
)

// B268: "allow all" never expires. The level chosen last is the default of
// new conversations, kept apart for the panel and for machines. Only turning
// "allow all" on asks for a verification.

const (
	defaultPermissionSetting     = "ai.default_permission"
	defaultHostPermissionSetting = "ai.default_host_permission"
)

// requireAllowAll guards choosing "allow all". inForce says it already is, for
// this conversation or as the default. API tokens never pass.
func requireAllowAll(ctx context.Context, inForce bool) error {
	if s := auth.FromContext(ctx); inForce && s != nil && !s.ViaToken {
		return nil
	}
	return auth.RequireElevated(ctx)
}

// defaultPermission is the level of a new panel conversation: the one chosen
// last, else what the old "confirm all writes" switch says (B60).
func (m *Module) defaultPermission(ctx context.Context) (string, error) {
	var confirmAll bool
	if err := optionalSetting(ctx, m, confirmSetting, &confirmAll); err != nil {
		return "", err
	}
	perm := permWrite
	if confirmAll {
		perm = permManual
	}
	err := optionalSetting(ctx, m, defaultPermissionSetting, &perm)
	return perm, err
}

// defaultHostPermission is the mode of a new machine conversation that does
// not name one.
func (m *Module) defaultHostPermission(ctx context.Context) (api.HostAgentPermission, error) {
	mode := api.Confirm
	if err := optionalSetting(ctx, m, defaultHostPermissionSetting, &mode); err != nil {
		return api.Confirm, err
	}
	if !mode.Valid() {
		return api.Confirm, nil
	}
	return mode, nil
}
