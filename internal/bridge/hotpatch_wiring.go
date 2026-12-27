package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/wssz527/kimiwork-plus/assets/injection"
	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/hotpatch"
	"github.com/wssz527/kimiwork-plus/internal/kimi"
)

var (
	errHotpatchModelHints  = errors.New("hotpatch_invalid_model_hints")
	errHotpatchCompatRules = errors.New("hotpatch_invalid_compat_rules")
)

var hotpatchOverrides struct {
	sync.Mutex
	manager *hotpatch.Manager
	version string
	err     error
}

func SyncHotpatchOverrides(patches *hotpatch.Manager) error {
	hotpatchOverrides.Lock()
	defer hotpatchOverrides.Unlock()
	if patches == nil {
		core.SetProvidersOverride(nil, nil)
		kimi.SetCompatRulesOverride(nil)
		injection.SetTranslationRendererOverride(nil)
		injection.SetSidebarMenuRendererOverride(nil)
		injection.SetPredictionRendererOverride(nil)
		hotpatchOverrides.manager, hotpatchOverrides.version, hotpatchOverrides.err = nil, "", nil
		return nil
	}
	version := patches.Status().CurrentBundleVersion
	if hotpatchOverrides.manager == patches && hotpatchOverrides.version == version {
		return hotpatchOverrides.err
	}
	var hints []core.ModelCatalogHint
	var rules *kimi.CompatRulesOverride
	var err error
	if raw, ok := patches.ReadModelHints(); ok && (json.Unmarshal(raw, &hints) != nil || hints == nil) {
		err = errHotpatchModelHints
	} else if raw, ok := patches.ReadCompatRules(); ok && (json.Unmarshal(raw, &rules) != nil || rules == nil) {
		err = errHotpatchCompatRules
	}
	if err == nil {
		providers, _ := patches.ReadProviders()
		core.SetProvidersOverride(providers, hints)
		kimi.SetCompatRulesOverride(rules)
		injection.SetTranslationRendererOverride(func() ([]byte, bool) {
			return patches.ReadInjection("translation-renderer.v1.js")
		})
		injection.SetSidebarMenuRendererOverride(func() ([]byte, bool) {
			return patches.ReadInjection("sidebar-menu.v1.js")
		})
		injection.SetPredictionRendererOverride(func() ([]byte, bool) {
			return patches.ReadInjection("prompt-prediction.v1.js")
		})
	}
	hotpatchOverrides.manager, hotpatchOverrides.version, hotpatchOverrides.err = patches, version, err
	return err
}

func applyHotpatch(ctx context.Context, patches *hotpatch.Manager) (hotpatch.Status, error) {
	status, err := patches.Apply(ctx)
	if err != nil {
		return status, err
	}
	if err = SyncHotpatchOverrides(patches); err != nil {
		rolledBack, rollbackErr := patches.Rollback()
		if rollbackErr == nil {
			status = rolledBack
			rollbackErr = SyncHotpatchOverrides(patches)
		}
		return status, errors.Join(err, rollbackErr)
	}
	return status, nil
}

func HotpatchRecoveryCheckHook(patches *hotpatch.Manager) func(context.Context) bool {
	if patches == nil {
		return nil
	}
	return func(ctx context.Context) bool {
		status, err := patches.Check(ctx)
		if err != nil || status.Available == nil || ctx.Err() != nil {
			return false
		}
		applied, err := applyHotpatch(ctx, patches)
		return err == nil && applied.CurrentBundleVersion != ""
	}
}
