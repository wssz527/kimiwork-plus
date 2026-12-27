package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/quota"
)

func (s *Service) stageConnectionSave(previous, d, in core.Document, changes map[string]*string) ([]string, error) {
	loginID := core.String(in["loginId"])
	var grant providerGrant
	var target core.Document
	if loginID != "" {
		var err error
		grant, err = s.signIn.approved(loginID)
		if err != nil {
			return nil, err
		}
		target = findConnection(d, core.String(in["loginConnectionId"]))
		if grant.connectionID != "" && (target["id"] != grant.connectionID || !grant.matches(findConnection(previous, grant.connectionID))) {
			return nil, errors.New("invalid_provider_login")
		}
		if _, hasKey := changes[core.String(target["apiKeyEnv"])]; hasKey || !grant.matches(target) || s.Keys == nil {
			return nil, errors.New("invalid_provider_login")
		}
	}
	for _, raw := range core.Rows(d["connections"]) {
		c := core.Object(raw)
		if !providerLogin(c) || target != nil && c["id"] == target["id"] {
			continue
		}
		if _, replaced := changes[core.String(c["apiKeyEnv"])]; !replaced {
			old := findConnection(previous, core.String(c["id"]))
			if old["baseURL"] != c["baseURL"] || old["providerPresetId"] != c["providerPresetId"] {
				return nil, errors.New("invalid_provider_login")
			}
		}
	}
	refs, err := s.stageCredentials(d, changes)
	if err != nil || target == nil {
		return refs, err
	}
	ref := loginRefPrefix + RandomKey()
	raw, _ := json.Marshal(grant)
	if err := stageCredential(s.Keys, ref, string(raw)+"\n"); err != nil {
		for _, staged := range refs {
			_ = s.Keys.Delete(staged)
		}
		return nil, err
	}
	target["apiKeyRef"] = ""
	target["providerLoginRef"] = ref
	return append(refs, ref), nil
}

func (s *Service) finishProviderSave(before, after, in core.Document) {
	if id := core.String(in["loginId"]); id != "" {
		s.signIn.mu.Lock()
		if f := s.signIn.current; f != nil && f.id == id {
			s.signIn.current = nil
		}
		s.signIn.mu.Unlock()
	}
	var retired []string
	for _, raw := range core.Rows(before["connections"]) {
		old := core.Object(raw)
		next := findConnection(after, core.String(old["id"]))
		if (providerLogin(old) || providerLogin(next) && core.String(old["apiKeyRef"]) != "") && credentialReference(next) != credentialReference(old) {
			retired = append(retired, credentialReference(old))
		}
	}
	s.discardUnreferencedCredentials(retired, "")
}

var providerGrantWrites sync.Mutex

func (r *Runtime) openCodeAccess(ctx context.Context, conn core.Document, client *http.Client) (providerGrant, error) {
	r.loginMu.Lock()
	defer r.loginMu.Unlock()
	grant, err := loadGrant(conn, r.keys)
	if err != nil || grant.Expires > time.Now().Add(5*time.Minute).Unix() {
		return grant, err
	}
	var token openCodeToken
	status, err := providerJSON(ctx, client, openCodeConsole+"/auth/device/token", "", core.Document{"client_id": "opencode-cli", "grant_type": "refresh_token", "refresh_token": grant.Refresh}, &token)
	if status == http.StatusBadRequest && token.Error == "invalid_grant" {
		return providerGrant{}, errors.New("provider_login_required")
	}
	if err != nil || status/100 != 2 {
		if grant.Expires > time.Now().Unix() {
			return grant, nil
		}
		return providerGrant{}, errors.New("provider_login_unreachable")
	}
	if err := token.apply(&grant); err != nil || !validProviderValue(grant.Org) {
		return providerGrant{}, errors.New("provider_login_required")
	}
	providerGrantWrites.Lock()
	defer providerGrantWrites.Unlock()
	d, _, err := r.store.Read()
	if err != nil || credentialReference(findConnection(d, core.String(conn["id"]))) != credentialReference(conn) {
		return providerGrant{}, errors.New("provider_login_required")
	}
	raw, _ := json.Marshal(grant)
	if err := r.keys.Set(credentialReference(conn), string(raw)+"\n"); err != nil {
		return providerGrant{}, err
	}
	return grant, nil
}

func (s *Service) savedOpenCodeGrant(ctx context.Context, conn core.Document, client *http.Client) (providerGrant, error) {
	s.mu.RLock()
	r, _ := s.Gateway.(*Runtime)
	s.mu.RUnlock()
	if r == nil {
		return loadGrant(conn, s.Keys)
	}
	return r.openCodeAccess(ctx, conn, client)
}

func (r *Runtime) openCodeAuth(conn core.Document, client *http.Client) func(*http.Request) error {
	return func(req *http.Request) error {
		if req.URL.Scheme != "https" || req.URL.Host != "opencode.ai" || !strings.HasPrefix(req.URL.Path, "/inference/") {
			return errors.New("invalid_provider_login")
		}
		grant, err := r.openCodeAccess(req.Context(), conn, client)
		if err != nil {
			return err
		}
		if req.Header.Get("x-api-key") != "" {
			req.Header.Set("x-api-key", grant.Access)
		} else {
			req.Header.Set("Authorization", "Bearer "+grant.Access)
		}
		req.Header.Set("x-opencode-org-id", grant.Org)
		return nil
	}
}

func (r *Runtime) providerQuota(conn core.Document, client *http.Client) quota.ProviderAccount {
	id, preset := core.String(conn["id"]), core.String(conn["providerPresetId"])
	return quota.ProviderAccount{ID: id, Name: core.String(conn["name"]), Preset: preset, Identity: credentialReference(conn),
		Access: func(ctx context.Context) (string, string, error) {
			if !providerLogin(conn) {
				key, err := credentialFor(conn, r.keys)
				return key, "", err
			}
			if preset == "opendesign" {
				grant, err := loadGrant(conn, r.keys)
				return grant.Control, "", err
			}
			grant, err := r.openCodeAccess(ctx, conn, client)
			return grant.Access, grant.Org, err
		},
	}
}
