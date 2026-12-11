package kimi

import (
	"context"
	"path/filepath"
	"time"
)

type accountModelSurface interface {
	accountModelConfig(context.Context, accountPage) (accountModelConfig, error)
}

// accountModelConfig is what one page reports about the loaded catalog. The two
// store generations answer in the same two sections; `credentialPublished` says
// whether the providers carry a credential reference at all, because the 3.2.28
// surface reports only whether a key is configured.
type accountModelConfig struct {
	providers           map[string]any
	models              map[string]any
	credentialPublished bool
}

type accountCatalogEntry struct {
	alias    string
	provider map[string]any
	model    map[string]any
}

// accountModelsSnapshot is one attempt's view of the configuration the runtime
// is being checked against. It is taken under mu at the top of each attempt so a
// Configure that lands mid-loop cannot leave the page check validating an older
// catalog than the one reconcile then verifies.
type accountModelsSnapshot struct {
	settings ControllerSettings
	native   *NativeIntegration
	gen      uint64
	child    *Child
	bridge   *BridgeHost
}

// accountModelsSkip says why an attempt has nothing to verify.
type accountModelsSkip string

const (
	accountModelsNone     accountModelsSkip = ""
	accountModelsInactive accountModelsSkip = "inactive"
	accountModelsInvalid  accountModelsSkip = "invalid_integration_path"
)

func (c *Controller) snapshotAccountModels(home string) (accountModelsSnapshot, accountModelsSkip) {
	c.mu.Lock()
	settings := c.settings
	gen := c.settingsGen
	child := c.child
	bridge := c.bridge
	c.mu.Unlock()
	mode := settings.integrationMode()
	if mode == IntegrationModeDirect {
		if settings.DirectSpec == nil || len(settings.DirectSpec.Models) == 0 {
			return accountModelsSnapshot{}, accountModelsInactive
		}
	} else if settings.GatewayURL == "" || len(settings.Models) == 0 {
		return accountModelsSnapshot{}, accountModelsInactive
	}
	native, err := NewNativeIntegration(settings.StateDir, home, mode)
	if err != nil {
		return accountModelsSnapshot{}, accountModelsInvalid
	}
	intent, err := readIntentSnapshot(native.stateDir)
	if err != nil || intent == nil || !intent.Active {
		return accountModelsSnapshot{}, accountModelsInactive
	}
	if mode == IntegrationModeDirect {
		if intent.Mode != IntegrationModeDirect {
			return accountModelsSnapshot{}, accountModelsInactive
		}
	} else if normalizeNativeURL(intent.URL) != normalizeNativeURL(settings.GatewayURL) {
		return accountModelsSnapshot{}, accountModelsInactive
	}
	return accountModelsSnapshot{settings: settings, native: native, gen: gen, child: child, bridge: bridge}, accountModelsNone
}

func (c *Controller) syncAccountModels(ctx context.Context, surface accountSurface, home, user string) (string, string) {
	scope := sha256Hex(user)
	imported := false
	reason := "account_models_runtime_unverified"
	ctx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	for attempt := 0; attempt < accountRuntimeRetries; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return "pending", reason
			case <-time.After(accountVerifyStep):
			}
		}
		if ctx.Err() != nil {
			return "pending", reason
		}
		// Every attempt starts from the configuration that is live now. A format
		// change mid-loop must invalidate the attempt, not silently validate the
		// page against the catalog the previous configuration had.
		snapshot, skip := c.snapshotAccountModels(home)
		switch skip {
		case accountModelsInactive:
			return "", ""
		case accountModelsInvalid:
			return "failed", string(accountModelsInvalid)
		}
		settings, native, mode := snapshot.settings, snapshot.native, snapshot.settings.integrationMode()
		if ok, retry := accountStillTheirs(ctx, surface, home, user); !ok {
			if retry {
				if ctx.Err() != nil {
					return "pending", reason
				}
				continue
			}
			return "failed", NativeAccountChanged
		}
		catalog, pending, needsImport := native.accountCatalog(settings, scope)
		if needsImport && !imported {
			if mode == IntegrationModeDirect {
				// A direct import carries provider keys, which settings never keep.
				// Only the explicit user action can supply them, so this reports the
				// outstanding import instead of inventing one.
				return "pending", firstNonEmpty(pending, "direct_import_required")
			}
			imported = true
			runtime, page, watching := watchAccountRuntime(ctx, surface)
			if watching {
				defer runtime.accountStopRuntimeWatch(context.WithoutCancel(ctx), page)
			}
			result, err := c.ImportModelsAuthorized(ctx)
			if err != nil || !result.OK {
				return "failed", firstNonEmpty(result.Reason, "account_models_import_failed")
			}
			if result.State == ImportStateAccountChanged {
				return "failed", NativeAccountChanged
			}
			if result.RequiresRestart && (!watching || !waitAccountRuntime(ctx, surface, runtime, page, home, user, true)) {
				return "pending", "account_models_runtime_unverified"
			}
			reason = "native_profile_pending"
			continue
		}
		if pending != "" {
			reason = pending
			if !needsImport && pending != "native_profile_pending" && pending != "config_not_generated" {
				return "failed", pending
			}
			continue
		}
		reason = "account_models_runtime_unverified"
		if !accountPageHasModels(ctx, surface, catalog) {
			continue
		}
		if ok, retry := accountStillTheirs(ctx, surface, home, user); !ok {
			if retry {
				if ctx.Err() != nil {
					return "pending", reason
				}
				continue
			}
			return "failed", NativeAccountChanged
		}
		integration, gen, stale := c.reconcileChecked(true, scope)
		if stale || gen != snapshot.gen || !integration.Applied || integration.Changed {
			reason = firstNonEmpty(integration.Reason, "account_models_not_verified")
			continue
		}
		if ok, retry := accountStillTheirs(ctx, surface, home, user); !ok {
			if retry {
				if ctx.Err() != nil {
					return "pending", reason
				}
				continue
			}
			return "failed", NativeAccountChanged
		}
		if !c.adoptVerifiedCatalog(snapshot, integration) {
			reason = "account_models_not_verified"
			continue
		}
		return "ready", ""
	}
	return "pending", reason
}

// adoptVerifiedCatalog records a catalog the runtime answered for. It never
// starts a new generation: this is evidence about the configuration the caller
// already reconciled, so bumping the generation here would make the result it
// just wrote stale.
//
// It also refuses to adopt evidence that no longer belongs to the attempt that
// produced it. The page and runtime reads between the reconcile and this call
// take time, and in it a later reconcile can commit its own result, an import
// can record a deferred restart, or the child can exit. Writing `Adopted` over
// any of those would claim a startup that never read this catalog.
func (c *Controller) adoptVerifiedCatalog(snapshot accountModelsSnapshot, integration IntegrationResult) bool {
	if integration.Readback == nil || integration.Readback.Generation <= 0 {
		return false
	}
	c.reconcileMu.Lock()
	defer c.reconcileMu.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.settingsGen != snapshot.gen {
		return false
	}
	// Identity, not mere presence: the child and bridge this attempt observed must
	// still be the ones the controller holds. A nil child (nothing managed yet)
	// is a valid identity too, so it is compared like any other value.
	if c.child != snapshot.child || c.bridge != snapshot.bridge {
		return false
	}
	if snapshot.child != nil {
		select {
		case <-snapshot.child.Exit():
			return false
		default:
		}
	}
	// The readback identity, not only the generation, must still be the one this
	// call reconciled: a background reconcile of the same generation can commit a
	// different readback, and adopting this one would replace it with older
	// evidence.
	if c.integration == nil || c.integration.Readback != integration.Readback || !c.integration.Applied {
		return false
	}
	c.deferredChild = nil
	c.loadedKnown, c.loadedGeneration = true, integration.Readback.Generation
	// The page answered with this catalog under this child, so the running
	// runtime is what read it. `Adopted` is that fact, not a startup guess.
	integration.Adopted = true
	c.integration = &integration
	return true
}

func (c *Controller) confirmRunningCatalog(ctx context.Context, result IntegrationResult, gen uint64) IntegrationResult {
	c.mu.Lock()
	if c.settingsGen != gen {
		c.mu.Unlock()
		return result
	}
	child, bridge, settings := c.child, c.bridge, c.settings
	deferred := c.deferredChild == child
	c.mu.Unlock()
	if child == nil || bridge == nil || deferred || result.Readback.Generation <= 0 {
		return result
	}
	surface, err := c.accountSurface()
	if err != nil {
		return result
	}
	home := c.kimiHome()
	user, verified := accountPageUser(ctx, surface)
	if !verified || sha256Hex(user) != result.Readback.AccountDigest || !accountConfigMatches(home, user) {
		return result
	}
	native, err := NewNativeIntegration(settings.StateDir, home, settings.integrationMode())
	if err != nil {
		return result
	}
	catalog, reason, _ := native.accountCatalog(settings, result.Readback.AccountDigest)
	if reason != "" || len(catalog) == 0 || !accountPageHasModels(ctx, surface, catalog) {
		return result
	}
	runtime, page, ok := accountRuntimeTarget(ctx, surface)
	if !ok {
		return result
	}
	ready, err := runtime.accountRuntimeReady(ctx, page, false)
	_ = runtime.accountStopRuntimeWatch(context.WithoutCancel(ctx), page)
	if err != nil || !ready {
		return result
	}
	current, verified := accountPageUser(ctx, surface)
	if !verified || current != user || !accountConfigMatches(home, user) || c.currentGeneration() != result.Readback.Generation {
		return result
	}
	// The commit takes reconcileMu before mu, so a configuration write that began
	// after the readback above cannot be answered with an adoption of the
	// configuration it replaced. Order stays reconcileMu -> mu; the caller
	// already holds accountSessionMu.
	c.reconcileMu.Lock()
	defer c.reconcileMu.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.settingsGen != gen || c.child != child || c.bridge != bridge || c.deferredChild == child || c.integration == nil || c.integration.Readback != result.Readback {
		return result
	}
	select {
	case <-child.Exit():
		return result
	default:
	}
	c.loadedKnown, c.loadedGeneration = true, result.Readback.Generation
	result.Adopted = true
	c.integration = &result
	return result
}

// accountStillTheirs reports whether the page and the profile still belong to
// the account this sync was started for.
//
//	true,  _      the page reports this account and the config holds it
//	false, true   nothing disproved the account, but nothing confirmed it: the
//	              page could not be read, or the config was being rewritten by
//	              the official generator at that moment. Retry.
//	false, false  the page reports a different account
//
// `account_changed` is only answered from the last case. A timeout, a reloaded
// page or a config that is momentarily absent is a state to retry, not a switch
// the user never made.
func accountStillTheirs(ctx context.Context, surface accountSurface, home, user string) (ok bool, retry bool) {
	current, verified := accountPageUser(ctx, surface)
	if !verified || current == "" {
		return false, true
	}
	if current != user {
		return false, false
	}
	matches, readable := accountConfigState(home, user)
	if !readable {
		// The generated config is being rewritten; the identity the page reports
		// is still this account, so this is a retry and not a mismatch.
		return false, true
	}
	if !matches {
		return false, false
	}
	return true, false
}

func accountPageHasModels(ctx context.Context, surface accountSurface, want []accountCatalogEntry) bool {
	models, ok := surface.(accountModelSurface)
	if !ok {
		return false
	}
	pages, err := surface.accountPages(ctx)
	if err != nil {
		return false
	}
	for _, page := range pages {
		if page.credentials {
			continue
		}
		config, err := models.accountModelConfig(ctx, page)
		if err != nil {
			continue
		}
		providers, entries := config.providers, config.models
		matches := providerMatches
		if !config.credentialPublished {
			matches = providerMatchesPublished
		}
		all := true
		for _, entry := range want {
			provider, _ := providers[stringField(entry.model, "provider")].(map[string]any)
			model, _ := entries[entry.alias].(map[string]any)
			if !matches(provider, entry.provider) || !modelMatchesGenerated(model, entry.model) {
				all = false
				break
			}
		}
		if all {
			return true
		}
	}
	return false
}

// Only the target account's exact profile can establish that an import is reusable.
func (n *NativeIntegration) accountCatalog(settings ControllerSettings, scope string) ([]accountCatalogEntry, string, bool) {
	if settings.integrationMode() == IntegrationModeDirect {
		return n.directCatalog(settings, scope)
	}
	store, storeErr := readJSONFile(filepath.Join(n.kimiDir, NativeWorkStore), maxStoreBytes)
	if storeErr != "" {
		return nil, "profile_store_" + storeErr, storeErr == "absent"
	}
	// Both store generations are keyed by the account key, which is already what
	// `scope` answers; comparing them directly is what makes a v3 `accounts` key
	// and a legacy `profiles` key select the same way.
	var profile map[string]any
	var account *nativeAccountV3
	for _, candidate := range kthProfiles(store) {
		if candidate.key == scope {
			profile, account = candidate.profile, candidate.v3
			break
		}
	}
	if profile == nil {
		return nil, "profile_missing", true
	}
	if pending, present := profile["pending"]; present && pending != nil {
		return nil, "native_profile_pending", false
	}
	if delisted, _ := profile["delisted"].(bool); delisted {
		return nil, "profile_delisted", true
	}
	target := normalizeNativeURL(settings.GatewayURL)
	staleURL := false
	if account != nil {
		// A v3 account states a base URL per provider, so every provider this
		// account holds must already point at the gateway.
		for _, value := range account.baseURLs {
			if value != target {
				staleURL = true
				break
			}
		}
	} else if normalizeNativeURL(stringField(profile, "baseUrl")) != target {
		staleURL = true
	}
	config, configErr := readJSONFile(filepath.Join(n.kimiDir, NativeWorkConfig), maxConfigBytes)
	if configErr != "" {
		return nil, "config_" + configErr, false
	}
	credentialRef := stringField(profile, "credentialRef")
	credentialMatches := false
	if account != nil && len(account.refs) > 0 {
		credentialMatches = settings.GatewayToken != ""
		for _, ref := range account.refs {
			credential, _ := section(config, "credentials")[ref].(map[string]any)
			if stringField(credential, "apiKey") != settings.GatewayToken {
				credentialMatches = false
				break
			}
		}
	} else {
		credential, _ := section(config, "credentials")[credentialRef].(map[string]any)
		credentialMatches = credentialRef != "" && settings.GatewayToken != "" && stringField(credential, "apiKey") == settings.GatewayToken
	}
	if staleURL {
		ownLoopback := credentialMatches
		if account != nil {
			for _, value := range account.baseURLs {
				ownLoopback = ownLoopback && isLoopbackGateway(value)
			}
		} else {
			ownLoopback = ownLoopback && isLoopbackGateway(normalizeNativeURL(stringField(profile, "baseUrl")))
		}
		if ownLoopback {
			return nil, "base_url_changed", true
		}
		return nil, "foreign_url", false
	}
	if !credentialMatches {
		return nil, "credential_changed", true
	}
	catalog, ok := normalizeCatalog(settings.Models)
	if !ok {
		return nil, "invalid_request", false
	}
	providers := section(section(config, "model"), "providers")
	models := section(section(config, "model"), "models")
	rows := profileRows(profile)
	entries := make([]accountCatalogEntry, 0, len(catalog))
	seen := make(map[string]bool, len(catalog))
	for _, entry := range catalog {
		family := "responses"
		if entry.protocol == "chat" {
			family = "kimi"
		}
		row, found := findRow(rows, entry.modelID, family)
		if !found || rowFamily(row) != family {
			return nil, "models_missing", true
		}
		alias, providerID := stringField(row, "alias"), stringField(row, "providerId")
		provider, _ := providers[providerID].(map[string]any)
		model, _ := models[alias].(map[string]any)
		if provider == nil || model == nil {
			return nil, "config_not_generated", false
		}
		wantProvider := desiredProviderTerms(target, credentialRef, providerID, providerType(row), account)
		wantModel := modelEntry(row)
		if !providerMatches(provider, wantProvider) {
			return nil, "foreign_provider", false
		}
		if !modelMatchesGenerated(model, wantModel) {
			return nil, "foreign_model", false
		}
		if seen[alias] {
			return nil, "profile_invalid", false
		}
		seen[alias] = true
		entries = append(entries, accountCatalogEntry{alias: alias, provider: wantProvider, model: wantModel})
	}
	return entries, "", false
}
