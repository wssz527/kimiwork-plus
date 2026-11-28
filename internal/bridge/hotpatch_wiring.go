package bridge

import (
	"context"
	"encoding/json"

	"github.com/wssz527/kimiwork-plus/assets/injection"
	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/hotpatch"
	"github.com/wssz527/kimiwork-plus/internal/kimi"
)

// SyncHotpatchOverrides pushes the active verified hotpatch payload into the
// core provider catalog, compatibility rule overrides, and injection renderer.
// Passing nil clears all overrides back to the embedded defaults.
func SyncHotpatchOverrides(patches *hotpatch.Manager) {
	if patches == nil {
		core.SetProvidersOverride(nil, nil)
		kimi.SetCompatRulesOverride(nil)
		injection.SetTranslationRendererOverride(nil)
		return
	}

	var providersBytes []byte
	if raw, ok := patches.ReadProviders(); ok && len(raw) > 0 {
		providersBytes = raw
	}
	var hints []core.ModelCatalogHint
	if raw, ok := patches.ReadModelHints(); ok && len(raw) > 0 {
		var parsed []core.ModelCatalogHint
		if json.Unmarshal(raw, &parsed) == nil {
			hints = parsed
		}
	}
	core.SetProvidersOverride(providersBytes, hints)

	var rules *kimi.CompatRulesOverride
	if raw, ok := patches.ReadCompatRules(); ok && len(raw) > 0 {
		var parsed kimi.CompatRulesOverride
		if json.Unmarshal(raw, &parsed) == nil {
			rules = &parsed
		}
	}
	kimi.SetCompatRulesOverride(rules)

	injection.SetTranslationRendererOverride(func() ([]byte, bool) {
		return patches.ReadInjection("translation-renderer.v1.js")
	})
}

// HotpatchRecoveryCheckHook returns a Native recovery hook that checks for a
// newer signed hotpatch bundle and applies it immediately when available.
func HotpatchRecoveryCheckHook(patches *hotpatch.Manager) func(context.Context) bool {
	if patches == nil {
		return nil
	}
	return func(ctx context.Context) bool {
		status, err := patches.Check(ctx)
		if err != nil || status.Available == nil || ctx.Err() != nil {
			return false
		}
		applied, err := patches.Apply(ctx)
		if err != nil {
			return false
		}
		SyncHotpatchOverrides(patches)
		return applied.CurrentBundleVersion != ""
	}
}
