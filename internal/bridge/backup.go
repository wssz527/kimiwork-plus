package bridge

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/kimi"
)

const (
	backupMaxBase64Bytes = 6 << 20
	backupCredConnPrefix = "conn:"
	backupCredTransKey   = "translation"
	backupCredProxyKey   = "proxy:url"
	backupCredTavilyKey  = "tavily"
)

var backupSlots = make(chan struct{}, 2)

func (s *Service) backupAction(ctx context.Context, path string, in core.Document) (any, error) {
	select {
	case backupSlots <- struct{}{}:
		defer func() { <-backupSlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if path == "/api/backup/export" {
		return s.exportBackup(ctx, in)
	}
	return s.importBackup(ctx, in)
}

func (s *Service) exportBackup(ctx context.Context, in core.Document) (core.Document, error) {
	passphrase, ok := in["passphrase"].(string)
	if !ok {
		return nil, core.ErrBackupPassphraseTooShort
	}
	saveToFile, _ := in["saveToFile"].(bool)

	payload, err := s.snapshotBackup()
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	sealed, err := core.SealBackup(passphrase, payload)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	summary := core.SummarizeBackup(payload)
	filename := "kimi-work-plus-backup-" + time.Now().Format("20060102-150405") + ".kwp"

	savedPath := ""
	if saveToFile {
		savedPath, err = s.writePrivateNamedExport(filename, sealed)
		if err != nil {
			return nil, err
		}
	}

	return core.Document{
		"ok":         true,
		"filename":   filename,
		"summary":    summary,
		"dataBase64": base64.StdEncoding.EncodeToString(sealed),
		"savedPath":  savedPath,
	}, nil
}

func (s *Service) snapshotBackup() (core.BackupPayload, error) {
	s.mutation.Lock()
	defer s.mutation.Unlock()
	d, _, err := s.Store.Read()
	if err != nil {
		return core.BackupPayload{}, err
	}

	creds := map[string]string{}
	for _, raw := range core.Rows(d["connections"]) {
		conn := core.Object(raw)
		id := core.String(conn["id"])
		if id == "" {
			continue
		}
		if providerLogin(conn) {
			continue
		}
		secret, credErr := credentialFor(conn, s.Keys)
		if credErr != nil || (core.String(conn["apiKeyRef"]) != "" && secret == "") {
			return core.BackupPayload{}, errors.New("credentials_unavailable")
		}
		if secret != "" {
			creds[backupCredConnPrefix+id] = secret
		}
	}
	if trCfg, trErr := savedTranslationSettings(d); trErr != nil {
		return core.BackupPayload{}, trErr
	} else if d["translation"] != nil {
		d["translation"] = translationDocument(trCfg)
		if key := s.translationKey(d, trCfg); key != "" {
			creds[backupCredTransKey] = key
		} else if trCfg.APIKeyRef != "" {
			return core.BackupPayload{}, errors.New("credentials_unavailable")
		}
	}
	if proxyURL := resolveProxyURL(d, s.Keys); proxyURL != "" && core.ProxyHasAuth(proxyURL) {
		creds[backupCredProxyKey] = proxyURL
	} else if core.ReadProxySettings(d).URLRef != "" {
		return core.BackupPayload{}, errors.New("proxy_unavailable")
	}
	if s.BackupExportExtra != nil {
		for k, v := range s.BackupExportExtra() {
			if k == backupCredTavilyKey && v == "" {
				return core.BackupPayload{}, errors.New("credentials_unavailable")
			}
			if k == backupCredTavilyKey && v != "" {
				creds[k] = v
			}
		}
	}

	payload := core.BackupPayload{
		SchemaVersion: core.BackupSchemaVersion,
		ExportedAt:    time.Now().UTC().Format(time.RFC3339),
		AppVersion:    Version,
		Config:        core.SanitizeBackupConfig(d),
		Credentials:   creds,
	}
	return payload, nil
}

func (s *Service) importBackup(ctx context.Context, in core.Document) (core.Document, error) {
	passphrase, ok := in["passphrase"].(string)
	if !ok || passphrase == "" {
		return nil, core.ErrBackupWrongPassphrase
	}
	encoded, ok := in["dataBase64"].(string)
	if !ok || strings.TrimSpace(encoded) == "" {
		return nil, core.ErrBackupInvalidFormat
	}
	trimmed := strings.TrimSpace(encoded)
	if len(trimmed) > backupMaxBase64Bytes {
		return nil, core.ErrBackupTooLarge
	}
	raw, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil {
		return nil, core.ErrBackupInvalidFormat
	}
	payload, err := core.OpenBackup(passphrase, raw)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = validatePortableBackup(payload); err != nil {
		return nil, err
	}
	summary := core.SummarizeBackup(payload)
	preview, valid := in["preview"].(bool)
	if _, ok := in["preview"]; ok && !valid {
		return nil, core.ErrBackupInvalidFormat
	}
	if preview {
		_, revision, readErr := s.Store.Read()
		if readErr != nil {
			return nil, readErr
		}
		return core.Document{
			"ok":       true,
			"preview":  true,
			"revision": revision,
			"summary":  summary,
		}, nil
	}

	mode := strings.TrimSpace(core.String(in["mode"]))
	if mode == "" {
		mode = "merge"
	}
	if mode != "merge" && mode != "replace" {
		return nil, errors.New("invalid_backup_mode")
	}

	s.mutation.Lock()
	defer s.mutation.Unlock()

	current, rev, err := s.Store.Read()
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if reqRev, ok := in["revision"]; ok && reqRev != rev {
		return nil, core.ErrConflict
	}
	previous := current
	next := cloneDocument(current)
	if next == nil {
		next = core.Document{"schemaVersion": 1}
	}

	backupCfg := core.SanitizeBackupConfig(payload.Config)
	if mode == "replace" {
		applyBackupReplace(next, backupCfg)
	} else {
		applyBackupMerge(next, backupCfg)
	}

	if tr := core.Object(backupCfg["translation"]); tr != nil && payload.Credentials[backupCredTransKey] == "" {
		next[translationKeyEnvDisabled] = true
		if old := core.Object(previous["translation"]); mode == "merge" && old != nil && old["customEndpoint"] == tr["customEndpoint"] && old["provider"] == tr["provider"] && core.String(old["apiKeyRef"]) != "" {
			core.Object(next["translation"])["apiKeyRef"] = old["apiKeyRef"]
		}
	} else if mode == "replace" {
		delete(next, translationKeyEnvDisabled)
	}
	for _, raw := range core.Rows(backupCfg["connections"]) {
		row := core.Object(raw)
		id := core.String(row["id"])
		dest := findConnection(next, id)
		if payload.Credentials[backupCredConnPrefix+id] == "" {
			delete(dest, "providerLoginRef")
			dest["apiKeyRef"] = ""
			if old := findConnection(previous, id); mode == "merge" && old != nil && old["baseURL"] == row["baseURL"] {
				if !providerLogin(old) {
					dest["apiKeyRef"] = credentialReference(old)
				} else if old["providerPresetId"] == row["providerPresetId"] {
					dest["providerLoginRef"] = old["providerLoginRef"]
				}
			}
		}
	}
	if err := core.Validate(next); err != nil {
		return nil, err
	}
	stagedRefs, err := s.stageBackupCredentials(next, payload.Credentials)
	if err != nil {
		return nil, err
	}
	committedOK := false
	defer func() {
		if !committedOK {
			s.discardStagedCredentials(stagedRefs)
		}
	}()
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	committed, newRev, err := s.Store.Commit(next, rev)
	if err != nil {
		return nil, err
	}
	defer s.InvalidateState("config", "policies")
	rollback := func(cause error) (core.Document, error) {
		restored, _, restoreErr := s.Store.Commit(previous, newRev)
		if restoreErr == nil && s.OnConfig != nil {
			restoreErr = s.OnConfig(restored)
		}
		if restoreErr != nil {
			return nil, errors.Join(cause, restoreErr)
		}
		return nil, cause
	}
	if s.OnConfig != nil {
		if err = s.OnConfig(committed); err != nil {
			return rollback(err)
		}
	}
	if err = ctx.Err(); err != nil {
		return rollback(err)
	}
	state, err := s.stateWithDoc(committed, newRev)
	if err != nil {
		return rollback(err)
	}
	if key := payload.Credentials[backupCredTavilyKey]; key != "" {
		if s.BackupImportExtra == nil {
			return rollback(errors.New("native_preview_unavailable"))
		}
		if err = s.BackupImportExtra(map[string]string{backupCredTavilyKey: key}); err != nil {
			return rollback(err)
		}
	}
	committedOK = true
	prevRefs := map[string]bool{}
	collectCredentialRefs(previous, prevRefs, "")
	oldRefs := make([]string, 0, len(prevRefs))
	for ref := range prevRefs {
		oldRefs = append(oldRefs, ref)
	}
	s.discardUnreferencedCredentials(oldRefs, "")
	if s.ScheduleAutoSync != nil {
		s.ScheduleAutoSync("/api/workspace", previous, committed)
	}
	_ = s.SyncExtBridge(committed)
	if mgr := s.extBridgeManager(); mgr != nil {
		mgr.BumpModelsConfigRev()
	}
	if state != nil {
		state["extBridge"] = s.extBridgeState(committed)
	}

	return core.Document{
		"ok":      true,
		"mode":    mode,
		"summary": summary,
		"state":   state,
	}, err
}

func validatePortableBackup(payload core.BackupPayload) error {
	d := payload.Config
	if err := core.Validate(d); err != nil {
		return err
	}
	if _, err := core.NormalizeSubagents(d["subagents"], core.Rows(d["models"])); err != nil {
		return err
	}
	if tr, err := core.TranslationSettings(d["translation"]); err != nil {
		return err
	} else if tr.APIKeyRef != "" {
		return core.ErrBackupInvalidFormat
	}
	if raw, ok := d["context"]; ok {
		var policy kimi.ContextPolicy
		if decodeStrict(raw, &policy) != nil || !policy.Valid() {
			return errors.New("invalid_context_policy")
		}
	}
	if raw, ok := d["kernelTuning"]; ok {
		var policy kimi.KernelTuningPolicy
		if decodeStrict(raw, &policy) != nil || !policy.Valid() {
			return errors.New("invalid_kernel_tuning")
		}
	}
	for _, group := range []string{"connections", "models"} {
		for _, raw := range core.Rows(d[group]) {
			row := core.Object(raw)
			for k := range row {
				switch strings.ToLower(k) {
				case "apikey", "apikeyref", "password", "authorization", "token", "secret":
					return core.ErrBackupInvalidFormat
				}
			}
		}
	}
	proxy := core.ReadProxySettings(d)
	if proxy.URLRef != "" || core.ProxyHasAuth(proxy.URL) && (!core.IsMaskedProxyURL(proxy.URL) || payload.Credentials[backupCredProxyKey] == "") {
		return core.ErrBackupInvalidFormat
	}
	for key, secret := range payload.Credentials {
		if strings.TrimSpace(secret) == "" || len(secret) > 64<<10 || strings.ContainsAny(secret, "\x00\r\n") {
			return core.ErrBackupInvalidFormat
		}
		switch key {
		case backupCredTavilyKey:
		case backupCredTransKey:
			if core.Object(d["translation"]) == nil {
				return core.ErrBackupInvalidFormat
			}
		case backupCredProxyKey:
			clean, err := core.ValidateProxyURL(secret)
			if err != nil || !core.ProxyHasAuth(clean) || core.IsMaskedProxyURL(clean) || core.MaskProxyURL(clean) != core.MaskProxyURL(proxy.URL) {
				return core.ErrBackupInvalidFormat
			}
		default:
			id, ok := strings.CutPrefix(key, backupCredConnPrefix)
			if !ok || findConnection(d, id) == nil {
				return core.ErrBackupInvalidFormat
			}
		}
	}
	return nil
}

func applyBackupReplace(dst, src core.Document) {
	keys := []string{
		"connections", "models", "subagents", "translation", "budget",
		"context", "kernelTuning",
		core.ProxySettingsKey, core.ResilienceSettingsKey, core.SidebarMenuSettingsKey, core.PromptPredictionKey, core.ExtBridgeSettingsKey,
		"integrationMode", core.AutoTakeoverKey, core.KimiK3CompatibilityKey,
	}
	for _, key := range keys {
		if val, ok := src[key]; ok && val != nil {
			dst[key] = cloneDocumentValue(val)
		} else if key == "connections" || key == "models" {
			dst[key] = []any{}
		} else {
			delete(dst, key)
		}
	}
}

func applyBackupMerge(dst, src core.Document) {
	dst["connections"] = mergeRowsByID(core.Rows(dst["connections"]), core.Rows(src["connections"]))
	dst["models"] = mergeRowsByID(core.Rows(dst["models"]), core.Rows(src["models"]))
	for _, key := range []string{
		"subagents", "translation", "budget", "context", "kernelTuning",
		core.ProxySettingsKey, core.ResilienceSettingsKey, core.SidebarMenuSettingsKey, core.PromptPredictionKey, core.ExtBridgeSettingsKey,
		"integrationMode", core.AutoTakeoverKey, core.KimiK3CompatibilityKey,
	} {
		if val, ok := src[key]; ok && val != nil {
			dst[key] = cloneDocumentValue(val)
		}
	}
}

func mergeRowsByID(existing, incoming []any) []any {
	out := make([]any, 0, len(existing)+len(incoming))
	indexByID := map[string]int{}
	for _, raw := range existing {
		cloned := cloneDocumentValue(raw)
		if obj := core.Object(cloned); obj != nil {
			if id := core.String(obj["id"]); id != "" {
				indexByID[id] = len(out)
			}
		}
		out = append(out, cloned)
	}
	for _, raw := range incoming {
		cloned := cloneDocumentValue(raw)
		obj := core.Object(cloned)
		if obj == nil {
			continue
		}
		id := core.String(obj["id"])
		if pos, exists := indexByID[id]; exists && id != "" {
			out[pos] = obj
		} else {
			if id != "" {
				indexByID[id] = len(out)
			}
			out = append(out, obj)
		}
	}
	return out
}

func (s *Service) stageBackupCredentials(d core.Document, creds map[string]string) ([]string, error) {
	if len(creds) == 0 {
		return nil, nil
	}
	if s.Keys == nil {
		return nil, errors.New("credentials_unavailable")
	}
	staged := []string{}
	rollback := func() {
		for _, ref := range staged {
			_ = s.Keys.Delete(ref)
		}
	}

	for _, raw := range core.Rows(d["connections"]) {
		conn := core.Object(raw)
		if conn == nil {
			continue
		}
		id := core.String(conn["id"])
		secret := strings.TrimSpace(creds[backupCredConnPrefix+id])
		if secret == "" {
			continue
		}
		ref := "connection-" + RandomKey()
		if err := stageCredential(s.Keys, ref, secret); err != nil {
			_ = s.Keys.Delete(ref)
			rollback()
			return nil, err
		}
		staged = append(staged, ref)
		delete(conn, "providerLoginRef")
		conn["apiKeyRef"] = ref
	}

	if secret := strings.TrimSpace(creds[backupCredTransKey]); secret != "" {
		if tr := core.Object(d["translation"]); tr != nil {
			ref := "translation-" + RandomKey()
			if err := stageCredential(s.Keys, ref, secret); err != nil {
				_ = s.Keys.Delete(ref)
				rollback()
				return nil, err
			}
			staged = append(staged, ref)
			tr["apiKeyRef"] = ref
			delete(d, translationKeyEnvDisabled)
		}
	}

	if proxySecret := strings.TrimSpace(creds[backupCredProxyKey]); proxySecret != "" {
		if pr := core.Object(d[core.ProxySettingsKey]); pr != nil {
			clean, err := core.ValidateProxyURL(proxySecret)
			if err != nil {
				rollback()
				return nil, err
			}
			if core.ProxyHasAuth(clean) {
				ref := "proxy-" + RandomKey()
				if err := stageCredential(s.Keys, ref, clean); err != nil {
					_ = s.Keys.Delete(ref)
					rollback()
					return nil, err
				}
				staged = append(staged, ref)
				pr["url"] = core.MaskProxyURL(clean)
				pr["urlRef"] = ref
			} else {
				pr["url"] = clean
				delete(pr, "urlRef")
			}
		}
	}

	return staged, nil
}

func (s *Service) exportDirectory() (string, error) {
	primaryDir := strings.TrimSpace(s.ExportDir)
	if primaryDir == "" {
		if home, homeErr := os.UserHomeDir(); homeErr == nil && strings.TrimSpace(home) != "" {
			primaryDir = filepath.Join(home, "Downloads")
		}
	}
	if primaryDir != "" {
		if info, statErr := os.Lstat(primaryDir); statErr == nil && info.IsDir() && filepath.IsAbs(primaryDir) {
			return primaryDir, nil
		}
	}
	if strings.TrimSpace(s.StateDir) != "" {
		fallbackDir := filepath.Join(s.StateDir, "exports")
		if mkErr := core.PrivateDirectory(fallbackDir); mkErr == nil {
			return fallbackDir, nil
		}
	}
	return "", errors.New("export_write_failed")
}

func (s *Service) writePrivateNamedExport(filename string, data []byte) (string, error) {
	if !filepath.IsLocal(filename) || filepath.Base(filename) != filename || strings.ContainsAny(filename, `/\:`) {
		return "", errors.New("export_write_failed")
	}
	dir, err := s.exportDirectory()
	if err != nil {
		return "", err
	}
	ext := filepath.Ext(filename)
	base := strings.TrimSuffix(filepath.Base(filename), ext)
	if base == "" || base == "." || base == ".." {
		base = "export"
	}
	file, err := os.CreateTemp(dir, ".kwp-*")
	if err != nil {
		return "", errors.New("export_write_failed")
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(data)
	if errors.Join(writeErr, file.Sync(), file.Close()) != nil {
		return "", errors.New("export_write_failed")
	}
	// Link publishes the completed file without replacing a concurrent export.
	for attempt := 1; attempt <= 1000; attempt++ {
		name := base + ext
		if attempt > 1 {
			name = base + "-" + strconv.Itoa(attempt) + ext
		}
		target := filepath.Join(dir, name)
		if err := os.Link(file.Name(), target); err == nil {
			return target, nil
		} else if !errors.Is(err, os.ErrExist) {
			return "", errors.New("export_write_failed")
		}
	}
	return "", errors.New("export_write_failed")
}
