package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/protocol"
)

type connectionProbeRequest struct {
	ConnectionID string `json:"connectionId"`
	PresetID     string `json:"presetId"`
	BaseURL      string `json:"baseUrl"`
	APIKey       string `json:"apiKey"`
	Model        string `json:"model"`
	Protocol     string `json:"protocol"`
	ProxyPolicy  string `json:"proxyPolicy"`
	TimeoutMs    int64  `json:"timeoutMs"`
}

func (s *Service) probeConnection(ctx context.Context, in core.Document) (protocol.ProbeResult, error) {
	var request connectionProbeRequest
	raw, _ := json.Marshal(in)
	if json.Unmarshal(raw, &request) != nil || request.TimeoutMs < 0 || len(request.Model) > 2048 || strings.ContainsAny(request.Model, "\r\n\x00") {
		return protocol.ProbeResult{}, errors.New("invalid_probe_request")
	}
	request.BaseURL = strings.TrimSpace(request.BaseURL)
	request.Model = strings.TrimSpace(request.Model)
	var saved map[string]any
	var doc core.Document
	if s.Store != nil {
		var err error
		doc, _, err = s.Store.Read()
		if err != nil {
			return protocol.ProbeResult{}, err
		}
	}
	if request.ConnectionID != "" {
		saved = findConnection(doc, request.ConnectionID)
		if saved == nil {
			return protocol.ProbeResult{}, errors.New("connection_unavailable")
		}
		if request.BaseURL == "" {
			request.BaseURL = core.String(saved["baseURL"])
		}
		if request.PresetID == "" {
			request.PresetID = core.String(saved["providerPresetId"])
		}
		if _, provided := in["protocol"]; !provided {
			request.Protocol = core.ConnectionProtocol(saved)
			if request.Protocol == "chat" && (request.PresetID == "anthropic" || strings.Contains(strings.ToLower(request.BaseURL), "anthropic")) {
				request.Protocol = "anthropic"
			}
		}
	}
	base, err := core.ValidateBaseURL(request.BaseURL)
	if err != nil {
		return protocol.ProbeResult{}, err
	}
	switch request.Protocol {
	case "", "auto", "chat", "responses", "anthropic":
	default:
		return protocol.ProbeResult{}, errors.New("invalid_probe_protocol")
	}
	var org string
	if request.APIKey == "" && saved != nil {
		savedBase, _ := core.ValidateBaseURL(core.String(saved["baseURL"]))
		if base == savedBase {
			if providerLogin(saved) && saved["providerPresetId"] != "opendesign" {
				client, e := proxyClientForConnection(doc, s.Keys, saved, base, request.ProxyPolicy)
				if e != nil {
					return protocol.ProbeResult{}, e
				}
				grant, e := s.savedOpenCodeGrant(ctx, saved, client)
				if e != nil {
					return protocol.ProbeResult{}, e
				}
				request.APIKey, org = grant.Access, grant.Org
			} else if request.APIKey, err = credentialFor(saved, s.Keys); err != nil {
				return protocol.ProbeResult{}, errors.New("credentials_unavailable")
			}
		}
	}
	if strings.ContainsAny(request.APIKey, "\r\n\x00") {
		return protocol.ProbeResult{}, errors.New("invalid_api_key")
	}
	timeout := request.TimeoutMs
	if timeout == 0 {
		timeout = 15000
	}
	deadline, cancel := context.WithTimeout(ctx, time.Duration(min(timeout, 30000))*time.Millisecond)
	defer cancel()
	preset := core.Preset(request.PresetID)
	modelsURL, publicModels := core.PresetModelsURL(base, preset)
	sessionHeader, userAgent := presetRequestHeaders(base, preset)
	proxyPolicy := strings.TrimSpace(request.ProxyPolicy)
	if proxyPolicy != "" {
		if _, err := core.ValidateProxyPolicy(proxyPolicy); err != nil {
			return protocol.ProbeResult{}, err
		}
	} else if saved != nil {
		proxyPolicy = core.ConnectionProxyPolicy(saved)
	}
	effPolicy, effProxyURL, err := effectiveProxyForPolicy(doc, s.Keys, proxyPolicy, base)
	if err != nil {
		return protocol.ProbeResult{}, err
	}
	result := protocol.Probe(deadline, protocol.ProbeRequest{
		BaseURL: base, APIKey: strings.TrimSpace(request.APIKey), Model: request.Model, PresetID: request.PresetID, Protocol: request.Protocol,
		ModelsURL: modelsURL, SessionHeader: sessionHeader, UserAgent: userAgent, PublicModels: publicModels,
		OptionalAPIKey: core.PresetOptionalAPIKey(base, preset), CatalogProtocols: core.PresetProtocols(preset),
		TranslatesAllTextModels: preset["translatesAllTextModels"] == true,
		OpenCodeOrg:             org,
		ProxyPolicy:             effPolicy,
		ProxyURL:                effProxyURL,
	})
	if result.OK {
		label := map[string]string{"chat": "Chat Completions", "responses": "Responses", "anthropic": "Anthropic Messages"}
		result.Message = fmt.Sprintf("连接测试通过（%s · %d ms）", label[result.DetectedProtocol], result.LatencyMs)
	} else {
		result.Message = message(result.Reason)
	}
	return result, nil
}
