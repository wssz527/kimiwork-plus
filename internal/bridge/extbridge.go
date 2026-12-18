package bridge

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/extbridge"
	"github.com/wssz527/kimiwork-plus/internal/protocol"
)

// effectiveExtBridgeSettings normalizes legacy v1.2.0-preview.4 flags
// (overrideOfficial=true, injectModels=false) that are no longer exposed in the
// v1.2.2 UI so persisted or restored configs never silently hijack official
// sidebar requests or suppress model injection.
func effectiveExtBridgeSettings(cfg core.ExtBridgeSettings) core.ExtBridgeSettings {
	if cfg.OverrideOfficial {
		cfg.OverrideOfficial = false
		if cfg.TargetModelID != "" {
			cfg.OverrideQuickActions = true
		}
	}
	cfg.InjectModels = true
	return cfg
}

func toExtBridgeConfig(cfg core.ExtBridgeSettings) extbridge.Config {
	cfg = effectiveExtBridgeSettings(cfg)
	var selected []string
	if len(cfg.SelectedModelIDs) > 0 {
		selected = append([]string(nil), cfg.SelectedModelIDs...)
	}
	return extbridge.Config{
		Enabled:              cfg.Enabled,
		Port:                 cfg.Port,
		TargetModelID:        cfg.TargetModelID,
		DefaultModelID:       cfg.DefaultModelID,
		OverrideQuickActions: cfg.OverrideQuickActions,
		OverrideOfficial:     cfg.OverrideOfficial,
		InjectModels:         cfg.InjectModels,
		HideOfficialModels:   cfg.HideOfficialModels,
		ModelSyncMode:        cfg.ModelSyncMode,
		SelectedModelIDs:     selected,
		AutoSystemProxy:      cfg.AutoSystemProxy,
	}
}

func kimiWorkExtBridgeProfile() extbridge.Profile {
	p := extbridge.KimiWorkProfile()
	p.MaxChatBodyBytes = protocol.BodyLimit
	return p
}

// AttachExtBridge creates and attaches an extbridge.Manager wired to this
// Service's Gateway, Store, and proxy settings. Safe to call once at startup.
func (s *Service) AttachExtBridge() *extbridge.Manager {
	profile := kimiWorkExtBridgeProfile()
	mgr := extbridge.NewManager(extbridge.Options{
		Profile:  profile,
		StateDir: s.StateDir,
		ChatHandler: func(w http.ResponseWriter, r *http.Request, _ string) {
			s.mu.RLock()
			gw := s.Gateway
			s.mu.RUnlock()
			gwKey := ""
			if tp, ok := gw.(interface{ Token() string }); ok {
				gwKey = tp.Token()
			}
			if gw == nil || gwKey == "" {
				extbridge.WriteOpenAIError(w, r.Header.Get("Origin"), profile.ErrorType, http.StatusServiceUnavailable, "gateway_unavailable", "KimiWork + 本机网关暂未就绪，请检查 KimiWork + 运行状态。")
				return
			}
			r.Header.Set("Authorization", "Bearer "+gwKey)
			gw.ServeHTTP(w, r)
		},
		ListModels: func(context.Context) []extbridge.GatewayModel {
			if s.Store == nil {
				return nil
			}
			d, _, err := s.Store.Read()
			if err != nil {
				return nil
			}
			return s.extBridgeModels(d)
		},
		OnModelsSynced: func() {
			s.InvalidateState("config")
		},
	})
	s.mu.Lock()
	s.ExtBridge = mgr
	s.mu.Unlock()
	return mgr
}

func (s *Service) extBridgeManager() *extbridge.Manager {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.ExtBridge
}

// SyncExtBridge applies the persisted extBridge configuration to the attached
// manager. Returns nil when no manager is attached.
func (s *Service) SyncExtBridge(d core.Document) error {
	mgr := s.extBridgeManager()
	if mgr == nil {
		return nil
	}
	if err := mgr.Configure(toExtBridgeConfig(core.ReadExtBridgeSettings(d))); err != nil {
		return err
	}
	mgr.SyncSilentSystemProxy(context.Background())
	return nil
}

func (s *Service) extBridgePACScript(ctx context.Context) string {
	if mgr := s.extBridgeManager(); mgr != nil {
		return mgr.PACScript(ctx)
	}
	if s.Store != nil {
		if d, _, err := s.Store.Read(); err == nil {
			cfg := core.ReadExtBridgeSettings(d)
			return extbridge.PACScript(cfg.Port, cfg.Enabled)
		}
	}
	return extbridge.PACScript(core.DefaultExtBridgePort, false)
}

func (s *Service) extBridgeState(d core.Document) core.Document {
	cfg := effectiveExtBridgeSettings(core.ReadExtBridgeSettings(d))
	models := s.extBridgeModels(d)
	recommended := recommendedExtBridgeModelID(models)

	var runtimeStatus extbridge.Status
	if mgr := s.extBridgeManager(); mgr != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		runtimeStatus = mgr.Status(ctx)
		cancel()
	} else {
		runtimeStatus = extbridge.Status{
			Running:    false,
			Port:       cfg.Port,
			TargetHost: extbridge.TargetHost,
		}
	}
	selectedIDs := make([]string, 0, len(cfg.SelectedModelIDs))
	selectedSet := make(map[string]struct{}, len(cfg.SelectedModelIDs))
	for _, id := range cfg.SelectedModelIDs {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			continue
		}
		if _, dup := selectedSet[trimmed]; dup {
			continue
		}
		selectedSet[trimmed] = struct{}{}
		selectedIDs = append(selectedIDs, trimmed)
	}
	injectedCount := 0
	if cfg.InjectModels {
		injectedCount = len(models)
		if cfg.ModelSyncMode == core.ExtBridgeModelSyncSelected {
			injectedCount = 0
			for _, m := range models {
				if _, ok := selectedSet[m.ID]; ok {
					injectedCount++
				}
			}
		}
	}
	var activeTarget any
	if cfg.TargetModelID != "" {
		found := false
		for _, m := range models {
			if m.ID == cfg.TargetModelID {
				activeTarget = core.Document{
					"id":            m.ID,
					"displayName":   m.DisplayName,
					"providerLabel": m.ProviderLabel,
					"isKimiCode":    m.IsKimiCode,
					"available":     true,
				}
				found = true
				break
			}
		}
		if !found {
			activeTarget = core.Document{
				"id":          cfg.TargetModelID,
				"displayName": cfg.TargetModelID,
				"available":   false,
			}
		}
	}
	var activeDefault any
	if cfg.DefaultModelID != "" {
		found := false
		for _, m := range models {
			if m.ID == cfg.DefaultModelID {
				_, inSelected := selectedSet[m.ID]
				inScope := cfg.ModelSyncMode != core.ExtBridgeModelSyncSelected || inSelected
				activeDefault = core.Document{
					"id":            m.ID,
					"displayName":   m.DisplayName,
					"providerLabel": m.ProviderLabel,
					"isKimiCode":    m.IsKimiCode,
					"available":     true,
					"inScope":       inScope,
				}
				found = true
				break
			}
		}
		if !found {
			activeDefault = core.Document{
				"id":          cfg.DefaultModelID,
				"displayName": cfg.DefaultModelID,
				"available":   false,
				"inScope":     false,
			}
		}
	}
	return core.Document{
		"enabled":              cfg.Enabled,
		"port":                 cfg.Port,
		"targetModelId":        cfg.TargetModelID,
		"defaultModelId":       cfg.DefaultModelID,
		"overrideQuickActions": cfg.OverrideQuickActions,
		"overrideOfficial":     cfg.OverrideOfficial,
		"injectModels":         cfg.InjectModels,
		"hideOfficialModels":   cfg.HideOfficialModels,
		"modelSyncMode":        cfg.ModelSyncMode,
		"selectedModelIds":     selectedIDs,
		"injectedModelCount":   injectedCount,
		"autoSystemProxy":      cfg.AutoSystemProxy,
		"recommendedModelId":   recommended,
		"activeTargetModel":    activeTarget,
		"activeDefaultModel":   activeDefault,
		"models":               models,
		"runtime":              runtimeStatus,
	}
}

func (s *Service) extBridgeModels(d core.Document) []extbridge.GatewayModel {
	if d == nil {
		return []extbridge.GatewayModel{}
	}
	conns := map[string]core.Document{}
	for _, raw := range core.Rows(d["connections"]) {
		c := core.Object(raw)
		if id := core.String(c["id"]); id != "" {
			conns[id] = c
		}
	}
	out := make([]extbridge.GatewayModel, 0, len(core.Rows(d["models"])))
	for _, raw := range core.Rows(d["models"]) {
		m := core.Object(raw)
		id := core.String(m["id"])
		if id == "" {
			continue
		}
		name := strings.TrimSpace(core.String(m["name"]))
		if name == "" {
			name = strings.TrimSpace(core.String(m["upstreamModelId"]))
		}
		if name == "" {
			name = id
		}
		connID := core.String(m["connectionId"])
		providerLabel := ""
		isKimiCode := false
		if c := conns[connID]; c != nil {
			providerLabel = core.String(c["name"])
			presetID := core.String(c["providerPresetId"])
			baseURL := strings.ToLower(core.String(c["baseURL"]))
			if providerLabel == "" && presetID != "" {
				if preset := core.Preset(presetID); preset != nil {
					providerLabel = core.String(preset["label"])
				}
			}
			isKimiCode = presetID == "kimi-code-cn" ||
				presetID == "kimi-code-global" ||
				strings.Contains(baseURL, "api.kimi.com/coding") ||
				strings.Contains(baseURL, "api.moonshot.ai/coding")
		}
		ctxWin := intFromAny(m["contextWindow"])
		if ctxWin <= 0 {
			ctxWin = intFromAny(m["contextLimit"])
		}
		var (
			efforts       []string
			defaultEffort string
		)
		if m["reasoning"] == true {
			var rawEfforts []string
			for _, e := range core.Rows(m["reasoningEfforts"]) {
				if es := core.String(e); es != "" {
					rawEfforts = append(rawEfforts, es)
				}
			}
			efforts, defaultEffort = protocol.NormalizeKimiEfforts(rawEfforts, core.String(m["defaultEffort"]))
		}
		out = append(out, extbridge.GatewayModel{
			ID:               id,
			DisplayName:      extbridge.CleanModelDisplayName(name, id, providerLabel),
			ProviderLabel:    providerLabel,
			ContextWindow:    ctxWin,
			SupportedEfforts: efforts,
			DefaultEffort:    defaultEffort,
			IsKimiCode:       isKimiCode,
		})
	}
	return out
}

func recommendedExtBridgeModelID(models []extbridge.GatewayModel) string {
	for _, m := range models {
		if m.IsKimiCode {
			return m.ID
		}
	}
	if len(models) > 0 {
		return models[0].ID
	}
	return ""
}

func intFromAny(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	default:
		return 0
	}
}

func (s *Service) saveExtBridge(ctx context.Context, in core.Document) (any, error) {
	return s.editExtBridge(ctx, in, false)
}

func (s *Service) extBridgeTakeoverAction(ctx context.Context, in core.Document) (any, error) {
	return s.editExtBridge(ctx, in, true)
}

func (s *Service) editExtBridge(ctx context.Context, in core.Document, takeover bool) (any, error) {
	s.mutation.Lock()
	defer s.mutation.Unlock()

	d, rev, err := s.Store.Read()
	if err != nil {
		return nil, err
	}
	reqRev := core.String(in["revision"])
	if reqRev == "" || reqRev != rev {
		return nil, core.ErrConflict
	}

	nextCfg := effectiveExtBridgeSettings(core.ReadExtBridgeSettings(d))

	mode := extbridge.SaveSettings
	if takeover {
		nextCfg.Enabled = true
		mode = extbridge.EnableOrDisable
		if in["allowHandover"] == true {
			mode = extbridge.SwitchOwner
		}
	}
	flags := map[string]*bool{
		"enabled": &nextCfg.Enabled, "autoSystemProxy": &nextCfg.AutoSystemProxy,
		"overrideQuickActions": &nextCfg.OverrideQuickActions, "overrideOfficial": &nextCfg.OverrideOfficial,
		"injectModels": &nextCfg.InjectModels, "hideOfficialModels": &nextCfg.HideOfficialModels,
	}
	for key, val := range in {
		if flag := flags[key]; flag != nil {
			v, ok := val.(bool)
			if !ok {
				return nil, errors.New("invalid_ext_bridge_settings")
			}
			*flag = v
			continue
		}
		switch key {
		case "revision":
		case "allowHandover":
			if _, ok := val.(bool); !ok || !takeover {
				return nil, errors.New("invalid_ext_bridge_settings")
			}
		case "port":
			port, ok := parseExtBridgePortInput(val)
			if !ok {
				return nil, errors.New("invalid_ext_bridge_port")
			}
			nextCfg.Port = port
		case "targetModelId":
			v, ok := val.(string)
			if !ok {
				return nil, errors.New("invalid_ext_bridge_settings")
			}
			nextCfg.TargetModelID = strings.TrimSpace(v)
		case "defaultModelId":
			v, ok := val.(string)
			if !ok {
				return nil, errors.New("invalid_ext_bridge_settings")
			}
			nextCfg.DefaultModelID = strings.TrimSpace(v)
		case "modelSyncMode":
			v, ok := val.(string)
			if !ok {
				return nil, errors.New("invalid_ext_bridge_settings")
			}
			mode := strings.ToLower(strings.TrimSpace(v))
			if mode != core.ExtBridgeModelSyncAll && mode != core.ExtBridgeModelSyncSelected {
				return nil, errors.New("invalid_ext_bridge_settings")
			}
			nextCfg.ModelSyncMode = mode
		case "selectedModelIds":
			ids, ok := parseExtBridgeStringSlice(val)
			if !ok {
				return nil, errors.New("invalid_ext_bridge_settings")
			}
			nextCfg.SelectedModelIDs = ids
		default:
			return nil, errors.New("invalid_ext_bridge_settings")
		}
	}

	// Normalize legacy overrideOfficial / injectModels flags after applying the
	// patch so v1.2.2 UI saves never leave hidden hijack or suppressed injection.
	nextCfg = effectiveExtBridgeSettings(nextCfg)

	// Auto-select recommended model (preferring Kimi Code) when enabling quick-action
	// override with no targetModelId yet specified.
	if nextCfg.OverrideQuickActions && nextCfg.TargetModelID == "" {
		if _, explicit := in["targetModelId"]; !explicit {
			if rec := recommendedExtBridgeModelID(s.extBridgeModels(d)); rec != "" {
				nextCfg.TargetModelID = rec
			}
		}
	}

	nextDoc := cloneDocument(d)
	if err := core.MergeExtBridgeSettings(nextDoc, nextCfg); err != nil {
		return nil, err
	}
	if err := core.Validate(nextDoc); err != nil {
		return nil, err
	}
	var committed core.Document
	var newRev string
	persist := func() (func() error, error) {
		var err error
		committed, newRev, err = s.Store.Commit(nextDoc, rev)
		if err != nil {
			return nil, err
		}
		return func() error { _, _, e := s.Store.Commit(d, newRev); return e }, nil
	}
	var res extbridge.TakeoverResult
	defer s.InvalidateState("config")
	if mgr := s.extBridgeManager(); mgr != nil {
		res, err = mgr.CommitSettings(ctx, toExtBridgeConfig(nextCfg), mode, persist)
	} else if !takeover {
		_, err = persist()
	} else {
		return nil, errors.New("ext_bridge_unavailable")
	}
	if err != nil {
		return nil, err
	}
	state, err := s.stateWithDoc(committed, newRev)
	out := core.Document{"ok": true, "state": state}
	if takeover {
		out["takeover"] = res
	}
	return out, err
}

func (s *Service) extBridgeSysProxyAction(ctx context.Context, apply bool) (any, error) {
	mgr := s.extBridgeManager()
	if mgr == nil {
		return nil, errors.New("ext_bridge_unavailable")
	}
	var (
		st  extbridge.SystemProxyStatus
		err error
	)
	if apply {
		st, err = mgr.ApplySystemProxy(ctx)
	} else {
		st, err = mgr.RestoreSystemProxy(ctx)
	}
	s.InvalidateState("config")
	if err != nil {
		return nil, errors.New(extbridge.ShortErrCode(err))
	}
	state, stateErr := s.State()
	if stateErr != nil {
		return core.Document{"ok": true, "systemProxy": st}, nil
	}
	return core.Document{"ok": true, "systemProxy": st, "state": state}, nil
}

func parseExtBridgeStringSlice(raw any) ([]string, bool) {
	if raw == nil {
		return nil, true
	}
	var items []string
	switch v := raw.(type) {
	case []string:
		items = v
	case []any:
		items = make([]string, 0, len(v))
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			items = append(items, s)
		}
	default:
		return nil, false
	}
	if len(items) > 500 {
		return nil, false
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, rawID := range items {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, true
}

func parseExtBridgePortInput(raw any) (int, bool) {
	if raw == nil {
		return core.DefaultExtBridgePort, true
	}
	var port int
	switch v := raw.(type) {
	case int:
		port = v
	case int64:
		port = int(v)
	case float64:
		if v != float64(int(v)) {
			return 0, false
		}
		port = int(v)
	default:
		return 0, false
	}
	if port == 0 {
		return core.DefaultExtBridgePort, true
	}
	if port < 1024 || port > 65535 {
		return 0, false
	}
	return port, true
}

func (s *Service) extBridgeCertAction(ctx context.Context, install bool) (any, error) {
	mgr := s.extBridgeManager()
	if mgr == nil {
		return nil, errors.New("ext_bridge_unavailable")
	}
	var (
		cert extbridge.CertInfo
		err  error
	)
	if install {
		cert, err = mgr.InstallCA(ctx)
	} else {
		cert, err = mgr.UninstallCA(ctx)
	}
	s.InvalidateState("config")
	if err != nil {
		return nil, errors.New(extbridge.ShortErrCode(err))
	}
	state, stateErr := s.State()
	if stateErr != nil {
		return core.Document{"ok": true, "cert": cert}, nil
	}
	return core.Document{"ok": true, "cert": cert, "state": state}, nil
}

func (s *Service) extBridgeTestAction(ctx context.Context) (any, error) {
	mgr := s.extBridgeManager()
	if mgr == nil {
		return nil, errors.New("ext_bridge_unavailable")
	}
	res := mgr.SelfTest(ctx)
	s.InvalidateState("config")
	return core.Document{"ok": res.OK, "result": res}, nil
}
