package bridge

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/wssz527/kimiwork-plus/internal/core"
)

func deleteConnection(d, in core.Document) (core.ConnectionRemoval, error) {
	cascade, valid := in["cascade"].(bool)
	if _, exists := in["cascade"]; exists && !valid {
		return core.ConnectionRemoval{}, errors.New("invalid_connections")
	}
	return core.DeleteConnection(d, core.String(in["connectionId"]), cascade)
}

func credentialReference(c map[string]any) string {
	if providerLogin(c) {
		return core.String(c["providerLoginRef"])
	}
	if ref, ok := c["apiKeyRef"]; ok {
		return core.String(ref)
	}
	return core.String(c["apiKeyEnv"])
}

func credentialFor(c map[string]any, keys KeyStore) (string, error) {
	if keys == nil {
		return "", nil
	}
	ref := credentialReference(c)
	if ref == "" {
		return "", nil
	}
	if providerLogin(c) {
		grant, err := loadGrant(c, keys)
		return grant.Access, err
	}
	return keys.Get(ref)
}

func (s *Service) authorizeConnectionCredentials(d core.Document) error {
	for _, value := range core.Rows(d["connections"]) {
		connection := core.Object(value)
		if _, err := credentialFor(connection, s.Keys); err != nil {
			if _, err := getVisibleCredential(s.Keys, credentialReference(connection)); err != nil {
				return err
			}
		}
	}
	return nil
}
func (s *Service) stageCredentials(d core.Document, changes map[string]*string) (staged []string, err error) {
	if len(changes) > 0 && s.Keys == nil {
		return nil, errors.New("credentials_unavailable")
	}
	created := []string{}
	defer func() {
		if err != nil {
			for _, ref := range created {
				if e := s.Keys.Delete(ref); e != nil {
					err = errors.New("credentials_cleanup_failed")
				}
			}
			staged = nil
			return
		}
		staged = created
	}()
	for _, v := range core.Rows(d["connections"]) {
		c := core.Object(v)
		value, changed := changes[core.String(c["apiKeyEnv"])]
		if !changed {
			continue
		}
		delete(c, "providerLoginRef")
		c["apiKeyRef"] = ""
		if value == nil || *value == "" {
			continue
		}
		// Immutable credentials become active only when the config journal commits their reference.
		ref := "connection-" + RandomKey()
		created = append(created, ref)
		if e := stageCredential(s.Keys, ref, *value); e != nil {
			return nil, e
		}
		c["apiKeyRef"] = ref
	}
	return created, nil
}

// discardStagedCredentials removes connection credentials that a failed save
// staged once no durable configuration refers to them. A commit can fail after
// it wrote the recovery journal, and the next start applies that journal, so a
// reference in either durable document keeps the key alive.
func (s *Service) discardStagedCredentials(refs []string) {
	s.discardUnreferencedCredentials(refs, "")
}

func (s *Service) discardUnreferencedCredentials(refs []string, clearedTranslationEnv string) {
	if len(refs) == 0 || s.Keys == nil {
		return
	}
	for _, ref := range refs {
		if strings.HasPrefix(ref, loginRefPrefix) {
			providerGrantWrites.Lock()
			defer providerGrantWrites.Unlock()
			break
		}
	}
	referenced, known := s.durableCredentialRefs(clearedTranslationEnv)
	if !known {
		return
	}
	for _, ref := range refs {
		if ref != "" && !referenced[ref] {
			_ = s.Keys.Delete(ref)
		}
	}
}

func (s *Service) durableCredentialRefs(clearedTranslationEnv string) (map[string]bool, bool) {
	refs := map[string]bool{}
	current, _, err := s.Store.Read()
	if err != nil {
		return nil, false
	}
	collectCredentialRefs(current, refs, clearedTranslationEnv)
	// Without the state directory the recovery journal cannot be inspected, and
	// a pending journal is the one document that can still activate these keys.
	if s.StateDir == "" {
		return nil, false
	}
	raw, err := core.ReadPrivateFile(filepath.Join(s.StateDir, "gateway.json.journal"), 4<<20)
	if errors.Is(err, os.ErrNotExist) {
		return refs, true
	}
	if err != nil {
		return nil, false
	}
	var pending struct {
		After core.Document `json:"after"`
	}
	if json.Unmarshal(raw, &pending) != nil || pending.After == nil {
		return nil, false
	}
	collectCredentialRefs(pending.After, refs, "")
	return refs, true
}

func collectCredentialRefs(d core.Document, refs map[string]bool, clearedTranslationEnv string) {
	for _, v := range core.Rows(d["connections"]) {
		connection := core.Object(v)
		if ref := credentialReference(connection); ref != "" {
			refs[ref] = true
		}
		if env := core.String(connection["apiKeyEnv"]); env != "" {
			refs[env] = true
		}
	}
	settings, err := savedTranslationSettings(d)
	if err != nil {
		translation := core.Object(d["translation"])
		settings.APIKeyRef = core.String(translation["apiKeyRef"])
		settings.APIKeyEnv = core.String(translation["apiKeyEnv"])
		settings.APIKeyEnvDisabled = false
	}
	if settings.APIKeyRef != "" {
		refs[settings.APIKeyRef] = true
	}
	if settings.APIKeyEnv != "" && !settings.APIKeyEnvDisabled && settings.APIKeyEnv != clearedTranslationEnv {
		refs[settings.APIKeyEnv] = true
	}
	if proxyRef := core.ReadProxySettings(d).URLRef; proxyRef != "" {
		refs[proxyRef] = true
	}
}
func findRow(rows any, id string) core.Document {
	for _, raw := range core.Rows(rows) {
		row := core.Object(raw)
		if row["id"] == id {
			return row
		}
	}
	return nil
}

func findConnection(d core.Document, id string) core.Document { return findRow(d["connections"], id) }
func findModel(d core.Document, id string) core.Document      { return findRow(d["models"], id) }

func connectionRows(d core.Document, keys KeyStore) []any {
	rows := []any{}
	modelCounts := make(map[string]int)
	for _, value := range core.Rows(d["models"]) {
		modelCounts[core.String(core.Object(value)["connectionId"])]++
	}
	for _, v := range core.Rows(d["connections"]) {
		c := core.Object(v)
		row := core.Document{}
		for k, v := range c {
			if k != "apiKeyRef" && k != "providerLoginRef" {
				row[k] = v
			}
		}
		key, err := credentialFor(c, keys)
		if err != nil {
			row["credentialError"] = core.ErrorCode(err)
			row["credentialRecovery"] = "resave-required"
		}
		if core.ConnectionProxyPolicy(c) == core.ProxyPolicyProxy && core.ReadProxySettings(d).Enabled && !core.IsProxyLoopback(core.String(c["baseURL"])) && resolveProxyURL(d, keys) == "" {
			row["credentialError"] = "proxy_unavailable"
		}
		row["modelCount"] = modelCounts[core.String(c["id"])]
		row["legacy"] = false
		if providerLogin(c) {
			row["accountLogin"] = true
		}
		row["apiKeySet"] = key != ""
		row["environment"] = core.Document{"apiKeySet": key != ""}
		rows = append(rows, row)
	}
	return rows
}
