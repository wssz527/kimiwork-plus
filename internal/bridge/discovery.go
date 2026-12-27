package bridge

import (
	"context"
	"errors"

	"github.com/wssz527/kimiwork-plus/internal/core"
)

func discoveryKey(c map[string]any) string {
	return core.String(c["id"]) + "\n" + core.String(c["baseURL"])
}
func (s *Service) discover(ctx context.Context, in core.Document) (any, error) {
	d, rev, e := s.Store.Read()
	if e != nil {
		return nil, e
	}
	if v, ok := in["revision"]; ok && v != rev {
		return nil, core.ErrConflict
	}
	base, key, preset, id := core.String(in["baseURL"]), core.String(in["apiKey"]), core.String(in["presetId"]), core.String(in["connectionId"])
	if base != "" {
		base, e = core.BaseURL(base)
		if e != nil {
			return nil, e
		}
	}
	if preset != "" && core.Preset(preset) == nil {
		return nil, errors.New("invalid_discovery")
	}
	var saved map[string]any
	var org string
	var savedLogin bool
	if id != "" {
		saved = findConnection(d, id)
		if saved == nil {
			return nil, errors.New("connection_unavailable")
		}
		if base == "" || base == saved["baseURL"] {
			base = core.String(saved["baseURL"])
			if own := core.String(saved["providerPresetId"]); own != "" {
				preset = own
			}
			savedLogin = key == "" && providerLogin(saved)
			if key == "" && (!savedLogin || preset == "opendesign") {
				key, e = credentialFor(saved, s.Keys)
				if e != nil {
					return nil, errors.New("credentials_unavailable")
				}
			}
		}
	}
	if loginID := core.String(in["loginId"]); loginID != "" {
		grant, err := s.signIn.approved(loginID)
		if err != nil {
			return nil, err
		}
		if id != "" || key != "" || preset != grant.Preset || base != loginBase(preset) || core.String(in["proxyPolicy"]) != "" {
			return nil, errors.New("invalid_provider_login")
		}
		if grant.connectionID != "" {
			saved = findConnection(d, grant.connectionID)
			if !grant.matches(saved) {
				return nil, errors.New("invalid_provider_login")
			}
		}
		key, org = grant.Access, grant.Org
	}
	overridePolicy := core.String(in["proxyPolicy"])
	if overridePolicy != "" {
		if _, e = core.ValidateProxyPolicy(overridePolicy); e != nil {
			return nil, e
		}
	}
	client, e := proxyClientForConnection(d, s.Keys, saved, base, overridePolicy)
	if e != nil {
		return nil, e
	}
	if (savedLogin || core.String(in["loginId"]) != "") && s.signIn.transport != nil {
		client.Transport = s.signIn.transport
	}
	if savedLogin && preset != "opendesign" {
		grant, err := s.savedOpenCodeGrant(ctx, saved, client)
		if err != nil {
			return nil, err
		}
		key, org = grant.Access, grant.Org
	}
	result, e := core.DiscoverWithClientOrg(ctx, base, key, preset, client, org)
	if e != nil {
		return nil, e
	}
	result["connectionId"] = nil
	if id != "" {
		result["connectionId"] = id
	}
	if result["state"] == "passed" && id != "" && saved != nil && base == saved["baseURL"] {
		s.mu.Lock()
		if s.discoveries == nil {
			s.discoveries = map[string]core.Document{}
		}
		s.discoveries[discoveryKey(saved)] = result
		s.mu.Unlock()
	}
	return result, nil
}
func (s *Service) search(in core.Document) (any, error) {
	query, ok := in["query"].(string)
	if !ok || len([]rune(query)) > 200 {
		return nil, errors.New("invalid_model_search")
	}
	presetID := core.String(in["presetId"])
	preset := core.Preset(presetID)
	if presetID != "" && preset == nil {
		return nil, errors.New("invalid_model_search")
	}
	var discovery core.Document
	if id := core.String(in["connectionId"]); id != "" {
		d, _, e := s.Store.Read()
		if e != nil {
			return nil, e
		}
		c := findConnection(d, id)
		if c == nil {
			return nil, errors.New("connection_unavailable")
		}
		if own := core.String(c["providerPresetId"]); own != "" {
			if presetID != "" && own != presetID {
				return nil, errors.New("preset_connection_mismatch")
			}
			preset = core.Preset(own)
		}
		s.mu.RLock()
		discovery = s.discoveries[discoveryKey(c)]
		s.mu.RUnlock()
	}
	return core.SearchCatalog(preset, discovery, query), nil
}
