package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/core"
)

const (
	openCodeConsole   = "https://opencode.ai/console"
	openDesignControl = "https://amr-api.open-design.ai"
	loginRefPrefix    = "provider-login-"
)

func loginBase(preset string) string {
	switch preset {
	case "opencode-go":
		return "https://opencode.ai/inference/go/openai/v1"
	case "opencode-zen":
		return "https://opencode.ai/inference/openai/v1"
	case "opendesign":
		return "https://amr-link.open-design.ai/v1"
	}
	return ""
}

type providerGrant struct {
	Preset       string
	Access       string
	Control      string `json:",omitempty"`
	Refresh      string `json:",omitempty"`
	Expires      int64  `json:",omitempty"`
	Org          string `json:",omitempty"`
	connectionID string
}

func (g providerGrant) matches(conn map[string]any) bool {
	return loginBase(g.Preset) != "" && conn["providerPresetId"] == g.Preset && conn["baseURL"] == loginBase(g.Preset)
}

func providerLogin(conn map[string]any) bool {
	return strings.HasPrefix(core.String(conn["providerLoginRef"]), loginRefPrefix)
}

func loadGrant(conn map[string]any, keys KeyStore) (providerGrant, error) {
	var grant providerGrant
	if keys == nil || !providerLogin(conn) {
		return grant, errors.New("credentials_unavailable")
	}
	raw, err := keys.Get(credentialReference(conn))
	if err != nil {
		return grant, err
	}
	if json.Unmarshal([]byte(raw), &grant) != nil || !grant.matches(conn) || !validProviderValue(grant.Access) {
		return providerGrant{}, errors.New("provider_login_required")
	}
	return grant, nil
}

func validProviderValue(value string) bool {
	return value != "" && len(value) <= 16384 && !strings.ContainsAny(value, "\r\n\x00")
}

type providerSignIn struct {
	mu        sync.Mutex
	current   *deviceFlow
	starting  string
	timer     *time.Timer
	transport http.RoundTripper
}

type deviceFlow struct {
	id, preset, device, secret, connectionID string
	until, next                              time.Time
	interval                                 time.Duration
	polling                                  bool
	grant                                    *providerGrant
	client                                   *http.Client
}

func providerJSON(ctx context.Context, client *http.Client, target, bearer string, body, result any) (int, error) {
	method := http.MethodGet
	var data []byte
	if body != nil {
		method = http.MethodPost
		data, _ = json.Marshal(body)
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(data))
	if err != nil {
		return 0, errors.New("provider_login_failed")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "KimiWorkPlus/"+Version)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	res, err := client.Do(req)
	if err != nil {
		return 0, errors.New("provider_login_unreachable")
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil || json.Unmarshal(raw, result) != nil {
		return res.StatusCode, errors.New("provider_login_failed")
	}
	return res.StatusCode, nil
}

func (s *Service) startProviderLogin(ctx context.Context, preset, connectionID string) (core.Document, error) {
	if loginBase(preset) == "" {
		return nil, errors.New("invalid_provider_login")
	}
	d, _, err := s.Store.Read()
	if err != nil {
		return nil, err
	}
	var saved core.Document
	if connectionID != "" {
		saved = findConnection(d, connectionID)
		if !(providerGrant{Preset: preset}).matches(saved) {
			return nil, errors.New("invalid_provider_login")
		}
	}
	client, err := proxyClientForConnection(d, s.Keys, saved, loginBase(preset), "")
	if err != nil {
		return nil, err
	}
	if s.signIn.transport != nil {
		client.Transport = s.signIn.transport
	}
	flow := &deviceFlow{id: RandomKey(), preset: preset, client: client, connectionID: connectionID}
	p := &s.signIn
	p.mu.Lock()
	p.starting, p.current = flow.id, nil
	p.mu.Unlock()
	var page, code string
	var interval int
	host := "opencode.ai"
	if preset == "opendesign" {
		host = "open-design.ai"
		var reply struct {
			DeviceID, DeviceSecret, UserCode, ActivationURL, ExpiresAt string
			PollIntervalSeconds                                        int
		}
		status, err := providerJSON(ctx, client, openDesignControl+"/api/v1/cli/device-authorizations", "", core.Document{"cliVersion": "0.1.4", "host": "KimiWorkPlus", "profile": "prod"}, &reply)
		if err != nil {
			return nil, err
		}
		if status/100 != 2 || !validProviderValue(reply.DeviceSecret) || reply.DeviceID == "." || reply.DeviceID == ".." {
			return nil, errors.New("provider_login_failed")
		}
		flow.device, flow.secret = reply.DeviceID, reply.DeviceSecret
		flow.until, _ = time.Parse(time.RFC3339, reply.ExpiresAt)
		page, code, interval = reply.ActivationURL, reply.UserCode, reply.PollIntervalSeconds
	} else {
		var reply struct {
			Device   string `json:"device_code"`
			UserCode string `json:"user_code"`
			URL      string `json:"verification_uri_complete"`
			Expires  int    `json:"expires_in"`
			Interval int
		}
		status, err := providerJSON(ctx, client, openCodeConsole+"/auth/device/code", "", core.Document{"client_id": "opencode-cli", "supports_org_scope": true}, &reply)
		if err != nil {
			return nil, err
		}
		if status/100 != 2 || reply.Expires <= 0 {
			return nil, errors.New("provider_login_failed")
		}
		flow.device, flow.until = reply.Device, time.Now().Add(time.Duration(min(1800, reply.Expires))*time.Second)
		base, _ := url.Parse(openCodeConsole + "/")
		activation, err := base.Parse(reply.URL)
		if err != nil || reply.URL == "" {
			return nil, errors.New("provider_login_failed")
		}
		page, code, interval = activation.String(), reply.UserCode, reply.Interval
	}
	u, err := url.Parse(page)
	if err != nil || u.Scheme != "https" || u.Host != host || u.User != nil || !validProviderValue(flow.device) {
		return nil, errors.New("provider_login_failed")
	}
	privateCode := flow.device
	if preset == "opendesign" {
		privateCode = flow.secret
	}
	validCode := validProviderValue(code) || preset == "opendesign" && code == ""
	if !validCode || len(code) > 64 || strings.Contains(page, privateCode) || code == privateCode {
		return nil, errors.New("provider_login_failed")
	}
	if flow.until.IsZero() || time.Until(flow.until) > 30*time.Minute {
		flow.until = time.Now().Add(10 * time.Minute)
	}
	if time.Until(flow.until) <= 0 {
		return nil, errors.New("provider_login_expired")
	}
	if interval <= 0 {
		interval = 3
	}
	flow.interval = time.Duration(min(1800, interval)) * time.Second
	flow.next = time.Now().Add(flow.interval)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.starting != flow.id {
		return nil, errors.New("provider_login_expired")
	}
	if _, err = s.openExternalHTTPS(page, "invalid_provider_login"); err != nil {
		return nil, err
	}
	p.current = flow
	p.expire(flow.id, flow.until)
	return core.Document{"loginId": flow.id, "code": code, "waitMs": flow.interval.Milliseconds()}, nil
}

func (p *providerSignIn) expire(id string, until time.Time) {
	if p.timer != nil {
		p.timer.Stop()
	}
	p.timer = time.AfterFunc(time.Until(until), func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if f := p.current; f != nil && f.id == id && !time.Now().Before(f.until) {
			p.current = nil
		}
	})
}

type openCodeToken struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
	Expires int    `json:"expires_in"`
	Org     string `json:"org_id"`
	Error   string `json:"error"`
}

func (token openCodeToken) apply(g *providerGrant) error {
	if !validProviderValue(token.Access) || token.Expires <= 0 || token.Expires > 365*86400 {
		return errors.New("provider_login_failed")
	}
	if token.Org != "" && (!validProviderValue(token.Org) || g.Org != "" && g.Org != token.Org) {
		return errors.New("provider_login_workspace")
	}
	g.Access = token.Access
	g.Expires = time.Now().Add(time.Duration(token.Expires) * time.Second).Unix()
	if token.Refresh != "" {
		g.Refresh = token.Refresh
	}
	if token.Org != "" {
		g.Org = token.Org
	}
	if !validProviderValue(g.Refresh) {
		return errors.New("provider_login_failed")
	}
	return nil
}

func (f *deviceFlow) exchange(ctx context.Context) (*providerGrant, bool, error) {
	grant := &providerGrant{Preset: f.preset, connectionID: f.connectionID}
	if f.preset == "opendesign" {
		var r struct{ Status, RuntimeKey, ControlKey string }
		status, err := providerJSON(ctx, f.client, openDesignControl+"/api/v1/cli/device-authorizations/"+url.PathEscape(f.device)+"/token", "", core.Document{"deviceSecret": f.secret}, &r)
		if status == http.StatusNotFound || status == http.StatusUnauthorized {
			return nil, false, errors.New("provider_login_expired")
		}
		if status == http.StatusTooManyRequests {
			return nil, true, nil
		}
		if status >= 500 || status == http.StatusAccepted && r.RuntimeKey == "" {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, err
		}
		switch strings.ToLower(r.Status) {
		case "expired":
			return nil, false, errors.New("provider_login_expired")
		case "denied", "cancelled", "canceled", "rejected":
			return nil, false, errors.New("provider_login_denied")
		case "pending", "waiting":
			return nil, false, nil
		}
		if r.RuntimeKey == "" && r.ControlKey == "" {
			return nil, false, nil
		}
		if status/100 != 2 || !validProviderValue(r.RuntimeKey) || !validProviderValue(r.ControlKey) {
			return nil, false, errors.New("provider_login_failed")
		}
		grant.Access, grant.Control = r.RuntimeKey, r.ControlKey
		return grant, false, nil
	}
	var token openCodeToken
	status, err := providerJSON(ctx, f.client, openCodeConsole+"/auth/device/token", "", core.Document{"client_id": "opencode-cli", "grant_type": "urn:ietf:params:oauth:grant-type:device_code", "device_code": f.device}, &token)
	if err != nil {
		return nil, false, err
	}
	switch token.Error {
	case "authorization_pending":
		return nil, false, nil
	case "slow_down":
		return nil, true, nil
	case "expired_token":
		return nil, false, errors.New("provider_login_expired")
	case "access_denied":
		return nil, false, errors.New("provider_login_denied")
	}
	if status/100 != 2 || token.apply(grant) != nil {
		return nil, false, errors.New("provider_login_failed")
	}
	var orgs []struct{ ID, Name string }
	status, err = providerJSON(ctx, f.client, openCodeConsole+"/api/orgs", grant.Access, nil, &orgs)
	if err != nil || status != 200 || len(orgs) == 0 {
		return nil, false, errors.New("provider_login_workspace")
	}
	if token.Org != "" {
		for _, org := range orgs {
			if org.ID == token.Org {
				grant.Org = org.ID
				return grant, false, nil
			}
		}
	} else if len(orgs) == 1 && validProviderValue(orgs[0].ID) {
		grant.Org = orgs[0].ID
		return grant, false, nil
	}
	return nil, false, errors.New("provider_login_workspace")
}

func (s *Service) providerLoginAction(ctx context.Context, in core.Document) (core.Document, error) {
	action := core.String(in["action"])
	if action == "start" {
		return s.startProviderLogin(ctx, core.String(in["presetId"]), core.String(in["connectionId"]))
	}
	p := &s.signIn
	p.mu.Lock()
	defer p.mu.Unlock()
	f := p.current
	if f == nil || f.id != core.String(in["loginId"]) || time.Now().After(f.until) {
		return nil, errors.New("provider_login_expired")
	}
	if action == "cancel" {
		p.current = nil
		return core.Document{"ok": true}, nil
	}
	if action != "poll" {
		return nil, errors.New("invalid_provider_login")
	}
	if f.grant != nil {
		return core.Document{"ready": true}, nil
	}
	if delay := time.Until(f.next); f.polling || delay > 0 {
		return core.Document{"waitMs": max(500, delay.Milliseconds())}, nil
	}
	f.polling = true
	p.mu.Unlock()
	grant, slow, err := f.exchange(ctx)
	p.mu.Lock()
	f.polling = false
	if p.current != f || time.Now().After(f.until) {
		return nil, errors.New("provider_login_expired")
	}
	if err != nil && core.ErrorCode(err) != "provider_login_unreachable" {
		p.current = nil
		return nil, err
	}
	if grant == nil {
		if slow {
			f.interval += 5 * time.Second
		}
		f.next = time.Now().Add(f.interval)
		return core.Document{"waitMs": f.interval.Milliseconds()}, nil
	}
	grant.connectionID = f.connectionID
	f.grant = grant
	f.device, f.secret = "", ""
	f.until = time.Now().Add(30 * time.Minute)
	p.expire(f.id, f.until)
	return core.Document{"ready": true}, nil
}

func (p *providerSignIn) approved(id string) (providerGrant, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f := p.current
	if f == nil || f.id != id || f.grant == nil || time.Now().After(f.until) {
		return providerGrant{}, errors.New("provider_login_expired")
	}
	return *f.grant, nil
}
