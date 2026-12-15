package bridge

import (
	"errors"
	"net/http"
	"strings"

	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/protocol"
)

func resolveProxyURL(d core.Document, keys KeyStore) string {
	cfg := core.ReadProxySettings(d)
	if cfg.URLRef == "" {
		if core.ProxyHasAuth(cfg.URL) {
			return ""
		}
		return cfg.URL
	}
	if keys == nil || !core.ValidProxyReference(cfg.URLRef) {
		return ""
	}
	secret, err := keys.Get(cfg.URLRef)
	if err != nil {
		return ""
	}
	clean, err := core.ValidateProxyURL(secret)
	if err != nil || !core.ProxyHasAuth(clean) || core.MaskProxyURL(clean) != core.MaskProxyURL(cfg.URL) {
		return ""
	}
	return clean
}

func effectiveProxyForPolicy(d core.Document, keys KeyStore, policy, target string) (string, string, error) {
	cfg := core.ReadProxySettings(d)
	if policy == core.ProxyPolicyDirect || core.IsProxyLoopback(target) {
		return core.ProxyPolicyDirect, "", nil
	}
	if cfg.Enabled && policy == core.ProxyPolicyProxy {
		proxyURL := resolveProxyURL(d, keys)
		if proxyURL == "" {
			return "", "", errors.New("proxy_unavailable")
		}
		return policy, proxyURL, nil
	}
	if cfg.Enabled {
		if proxy := core.SystemProxyForTarget(target); proxy != "" {
			return core.ProxyPolicyProxy, proxy, nil
		}
	}
	return core.ProxyPolicySystem, "", nil
}

func proxyClientForConnection(d core.Document, keys KeyStore, conn map[string]any, baseURL, overridePolicy string) (*http.Client, error) {
	policy := strings.TrimSpace(overridePolicy)
	if policy == "" {
		policy = core.ConnectionProxyPolicy(conn)
	}
	effectivePolicy, proxyURL, err := effectiveProxyForPolicy(d, keys, policy, baseURL)
	if err != nil {
		return nil, err
	}
	return protocol.HTTPClientForProxy(baseURL, effectivePolicy, proxyURL, nil)
}

func (s *Service) proxyState(d core.Document) core.Document {
	cfg := core.ReadProxySettings(d)
	effective := resolveProxyURL(d, s.Keys)
	hasAuth := cfg.URLRef != "" || core.ProxyHasAuth(effective)
	masked := core.MaskProxyURL(effective)
	if masked == "" && cfg.URL != "" {
		masked = core.MaskProxyURL(cfg.URL)
	}
	return core.Document{
		"enabled":    cfg.Enabled,
		"url":        masked,
		"hasAuth":    hasAuth,
		"configured": effective != "",
	}
}

func (s *Service) saveProxy(in core.Document) (any, error) {
	s.mutation.Lock()
	defer s.mutation.Unlock()

	d, rev, err := s.Store.Read()
	if err != nil {
		return nil, err
	}
	if reqRev := core.String(in["revision"]); reqRev == "" || reqRev != rev {
		return nil, core.ErrConflict
	}

	previous := cloneDocument(d)
	if rawID, exists := in["connectionId"]; exists {
		id := core.String(rawID)
		policy, policyErr := core.ValidateProxyPolicy(in["proxyPolicy"])
		if id == "" || policyErr != nil || policy == "" || len(in) != 3 {
			return nil, errors.New("invalid_proxy_policy")
		}
		conn := findConnection(d, id)
		if conn == nil {
			return nil, errors.New("connection_unavailable")
		}
		if policy == core.ProxyPolicySystem {
			delete(conn, "proxyPolicy")
		} else {
			conn["proxyPolicy"] = policy
		}
		return s.commitProxy(previous, d, rev, "", "")
	}
	current := core.ReadProxySettings(d)
	enabled := current.Enabled
	if raw, ok := in["enabled"]; ok {
		v, valid := raw.(bool)
		if !valid {
			return nil, errors.New("invalid_proxy_settings")
		}
		enabled = v
	}
	clearURL := false
	if raw, ok := in["clearUrl"]; ok {
		v, valid := raw.(bool)
		if !valid {
			return nil, errors.New("invalid_proxy_settings")
		}
		clearURL = v
	}

	var stagedRef string
	var obsoleteRef string
	next := current
	next.Enabled = enabled

	if clearURL {
		obsoleteRef = current.URLRef
		next.URL = ""
		next.URLRef = ""
	} else if rawURL, provided := in["url"]; provided {
		urlStr, valid := rawURL.(string)
		if !valid {
			return nil, errors.New("invalid_proxy_url")
		}
		clean, err := core.ValidateProxyURL(urlStr)
		if err != nil {
			return nil, err
		}
		if clean == "" {
			obsoleteRef = current.URLRef
			next.URL = ""
			next.URLRef = ""
		} else {
			// Keep existing encrypted auth proxy intact when the panel sends back the masked placeholder unchanged.
			if core.IsMaskedProxyURL(clean) {
				if current.URLRef == "" || clean != current.URL {
					return nil, errors.New("invalid_proxy_url")
				}
			} else if core.ProxyHasAuth(clean) {
				if s.Keys == nil {
					return nil, errors.New("credentials_unavailable")
				}
				ref := "proxy-" + RandomKey()
				if err := stageCredential(s.Keys, ref, clean); err != nil {
					_ = s.Keys.Delete(ref)
					return nil, err
				}
				stagedRef = ref
				obsoleteRef = current.URLRef
				next.URL = core.MaskProxyURL(clean)
				next.URLRef = ref
			} else {
				obsoleteRef = current.URLRef
				next.URL = clean
				next.URLRef = ""
			}
		}
	}

	if err := core.MergeProxySettings(d, next); err != nil {
		if stagedRef != "" && s.Keys != nil {
			_ = s.Keys.Delete(stagedRef)
		}
		return nil, err
	}
	return s.commitProxy(previous, d, rev, stagedRef, obsoleteRef)
}

func (s *Service) commitProxy(previous, d core.Document, rev, stagedRef, obsoleteRef string) (any, error) {
	d, nextRev, err := s.Store.Commit(d, rev)
	if err != nil {
		if stagedRef != "" {
			s.discardStagedCredentials([]string{stagedRef})
		}
		return nil, err
	}
	defer s.InvalidateState("config")
	if s.OnConfig != nil {
		if err = s.OnConfig(d); err != nil {
			restored, _, rollbackErr := s.Store.Commit(previous, nextRev)
			if rollbackErr == nil {
				rollbackErr = s.OnConfig(restored)
			}
			if stagedRef != "" {
				s.discardStagedCredentials([]string{stagedRef})
			}
			return nil, errors.Join(err, rollbackErr)
		}
	}
	if core.ValidProxyReference(obsoleteRef) {
		s.discardUnreferencedCredentials([]string{obsoleteRef}, "")
	}
	state, err := s.stateWithDoc(d, nextRev)
	return core.Document{"ok": true, "state": state}, err
}
