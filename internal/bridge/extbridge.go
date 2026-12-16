package bridge

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/extbridge"
)

// AttachExtBridge creates and attaches an extbridge.Manager wired to this
// Service's Gateway, Store, and proxy settings. Safe to call once at startup.
func (s *Service) AttachExtBridge() *extbridge.Manager {
	mgr := extbridge.NewManager(extbridge.Options{
		StateDir: s.StateDir,
		Gateway: func() http.Handler {
			s.mu.RLock()
			defer s.mu.RUnlock()
			return s.Gateway
		},
		GatewayKey: func() string {
			s.mu.RLock()
			g := s.Gateway
			s.mu.RUnlock()
			if tp, ok := g.(interface{ Token() string }); ok {
				return tp.Token()
			}
			return ""
		},
		ListModels: func() []extbridge.GatewayModel {
			if s.Store == nil {
				return nil
			}
			d, _, err := s.Store.Read()
			if err != nil {
				return nil
			}
			return s.extBridgeModels(d)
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
	return mgr.Configure(core.ReadExtBridgeSettings(d))
}

func (s *Service) extBridgePACScript() string {
	if mgr := s.extBridgeManager(); mgr != nil {
		st := mgr.Status(context.Background())
		return extbridge.PACScript(st.Port, st.Running)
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
	cfg := core.ReadExtBridgeSettings(d)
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
	return core.Document{
		"enabled":            cfg.Enabled,
		"port":               cfg.Port,
		"targetModelId":      cfg.TargetModelID,
		"overrideOfficial":   cfg.OverrideOfficial,
		"injectModels":       cfg.InjectModels,
		"recommendedModelId": recommended,
		"models":             models,
		"runtime":            runtimeStatus,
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
		name := core.String(m["name"])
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
		var efforts []string
		if m["reasoning"] == true {
			for _, e := range core.Rows(m["reasoningEfforts"]) {
				if es := core.String(e); es != "" {
					efforts = append(efforts, es)
				}
			}
		}
		out = append(out, extbridge.GatewayModel{
			ID:               id,
			DisplayName:      name,
			ProviderLabel:    providerLabel,
			ContextWindow:    ctxWin,
			SupportedEfforts: efforts,
			DefaultEffort:    core.String(m["defaultEffort"]),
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

func (s *Service) saveExtBridge(in core.Document) (any, error) {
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

	prevCfg := core.ReadExtBridgeSettings(d)
	nextCfg := prevCfg

	for key, val := range in {
		switch key {
		case "revision":
		case "enabled":
			v, ok := val.(bool)
			if !ok {
				return nil, errors.New("invalid_ext_bridge_settings")
			}
			nextCfg.Enabled = v
		case "overrideOfficial":
			v, ok := val.(bool)
			if !ok {
				return nil, errors.New("invalid_ext_bridge_settings")
			}
			nextCfg.OverrideOfficial = v
		case "injectModels":
			v, ok := val.(bool)
			if !ok {
				return nil, errors.New("invalid_ext_bridge_settings")
			}
			nextCfg.InjectModels = v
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
		default:
			return nil, errors.New("invalid_ext_bridge_settings")
		}
	}

	// Auto-select recommended model (preferring Kimi Code) if enabling for the
	// first time with no targetModelId yet specified.
	if nextCfg.Enabled && nextCfg.TargetModelID == "" {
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

	mgr := s.extBridgeManager()
	if mgr != nil {
		if err := mgr.Configure(nextCfg); err != nil {
			return nil, err
		}
	}
	committed, newRev, err := s.Store.Commit(nextDoc, rev)
	if err != nil {
		if mgr != nil {
			_ = mgr.Configure(prevCfg)
		}
		return nil, err
	}
	defer s.InvalidateState("config")

	state, err := s.stateWithDoc(committed, newRev)
	return core.Document{"ok": true, "state": state}, err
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
		code := err.Error()
		if idx := strings.Index(code, ":"); idx > 0 {
			code = strings.TrimSpace(code[:idx])
		}
		return nil, errors.New(code)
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
