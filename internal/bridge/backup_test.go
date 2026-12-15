package bridge

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wssz527/kimiwork-plus/internal/core"
)

const backupTestPassphrase = "backup-" + "kwp-review-passphrase" + "-passphrase"

func sealedBackup(t *testing.T, payload core.BackupPayload) []byte {
	t.Helper()
	sealed, err := core.SealBackup(backupTestPassphrase, payload)
	if err != nil {
		t.Fatalf("SealBackup: %v", err)
	}
	return sealed
}

func importBackupRequest(sealed []byte, mode string, preview bool) core.Document {
	in := core.Document{
		"passphrase": backupTestPassphrase,
		"dataBase64": base64.StdEncoding.EncodeToString(sealed),
		"preview":    preview,
	}
	if mode != "" {
		in["mode"] = mode
	}
	return in
}

func seedLegacyConnection(t *testing.T, s *Service, keys testKeys, ref string) {
	t.Helper()
	_, rev, err := s.Store.Read()
	if err != nil {
		t.Fatal(err)
	}
	d, _, err := s.Store.Update(rev, func(d core.Document) error {
		row := core.Document{"id": "legacy", "name": "Legacy", "baseURL": "http://127.0.0.1:9999/v1", "protocols": []any{"chat"}}
		if ref != "" {
			row["apiKeyRef"] = ref
		}
		d["connections"] = []any{row}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = d
	if ref != "" {
		keys[ref] = "old-local-key"
	}
}

func TestImportBackupRollbackAfterApplyOrTavilyFailure(t *testing.T) {
	sealed := sealedBackup(t, core.BackupPayload{Config: core.Document{"connections": []any{core.Document{"id": "legacy", "name": "Updated", "baseURL": "https://test.invalid/v1", "protocols": []any{"chat"}}}, "models": []any{}}, Credentials: map[string]string{"conn:legacy": "replacement", backupCredTavilyKey: "provider"}})
	for _, stage := range []string{"apply", "provider"} {
		t.Run(stage, func(t *testing.T) {
			keys := testKeys{}
			s := newConfigPanelTestService(t, keys)
			seedLegacyConnection(t, s, keys, "old-ref")
			_, rev, _ := s.Store.Read()
			applied := ""
			s.OnConfig = func(d core.Document) error {
				applied = core.Revision(d)
				if stage == "apply" && applied != rev {
					return errors.New("apply_failed")
				}
				return nil
			}
			s.BackupImportExtra = func(map[string]string) error { return errors.New("provider_failed") }
			if _, err := s.importBackup(context.Background(), importBackupRequest(sealed, "replace", false)); err == nil {
				t.Fatal("lost import error")
			}
			_, after, err := s.Store.Read()
			if err != nil || after != rev || applied != rev || len(keys) != 1 || keys["old-ref"] != "old-local-key" {
				t.Fatal("rollback did not restore prior config and keys")
			}
		})
	}
}

func TestImportMergeReplacesLegacyCredentialAndRetiresOldRef(t *testing.T) {
	keys := testKeys{}
	s := newConfigPanelTestService(t, keys)
	seedLegacyConnection(t, s, keys, "legacy-ref")
	sealed := sealedBackup(t, core.BackupPayload{
		Config: core.Document{
			"connections": []any{core.Document{"id": "legacy", "name": "Legacy (from other machine)", "baseURL": "http://127.0.0.1:9999/v1", "protocols": []any{"chat"}}},
			"models":      []any{},
		},
		Credentials: map[string]string{"conn:legacy": "new-imported-key"},
	})
	out, err := s.importBackup(context.Background(), importBackupRequest(sealed, "merge", false))
	if err != nil {
		t.Fatalf("importBackup: %v", err)
	}
	_ = out
	d, _, err := s.Store.Read()
	if err != nil {
		t.Fatal(err)
	}
	row := core.Object(core.Rows(d["connections"])[0])
	if row["name"] != "Legacy (from other machine)" {
		t.Fatalf("backup row did not win the merge: %v", row)
	}
	ref := core.String(row["apiKeyRef"])
	if ref == "" || ref == "legacy-ref" {
		t.Fatalf("imported credential did not get a fresh reference: %q", ref)
	}
	if value, _ := s.Keys.Get(ref); value != "new-imported-key" {
		t.Fatalf("imported credential unreadable: %q", value)
	}
	if value, _ := s.Keys.Get("legacy-ref"); value != "" {
		t.Fatalf("retired reference was not cleaned up: %q", value)
	}
}

func TestImportMergeWithoutReplacementKeepsExistingCredential(t *testing.T) {
	keys := testKeys{}
	s := newConfigPanelTestService(t, keys)
	seedLegacyConnection(t, s, keys, "legacy-ref")
	sealed := sealedBackup(t, core.BackupPayload{
		Config: core.Document{
			"connections": []any{core.Document{"id": "legacy", "name": "Legacy (from other machine)", "baseURL": "http://127.0.0.1:9999/v1", "protocols": []any{"chat"}}},
			"models":      []any{},
		},
		Credentials: map[string]string{},
	})
	if _, err := s.importBackup(context.Background(), importBackupRequest(sealed, "merge", false)); err != nil {
		t.Fatalf("importBackup: %v", err)
	}
	d, _, err := s.Store.Read()
	if err != nil {
		t.Fatal(err)
	}
	row := core.Object(core.Rows(d["connections"])[0])
	if row["apiKeyRef"] != "legacy-ref" {
		t.Fatalf("merge dropped the local credential reference: %v", row)
	}
	if value, _ := s.Keys.Get("legacy-ref"); value != "old-local-key" {
		t.Fatalf("merge deleted the local credential: %q", value)
	}
}

func TestImportReplaceRemovesOrphanCredentials(t *testing.T) {
	keys := testKeys{"a-ref": "key-a", "b-ref": "key-b"}
	s := newConfigPanelTestService(t, keys)
	_, rev, err := s.Store.Read()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.Store.Update(rev, func(d core.Document) error {
		d["connections"] = []any{
			core.Document{"id": "aaa", "name": "A", "baseURL": "http://127.0.0.1:9991/v1", "apiKeyRef": "a-ref", "protocols": []any{"chat"}},
			core.Document{"id": "bbb", "name": "B", "baseURL": "http://127.0.0.1:9992/v1", "apiKeyRef": "b-ref", "protocols": []any{"chat"}},
		}
		d["budget"] = map[string]any{"enabled": true, "currency": "USD", "daily": map[string]any{"limit": 5.0, "action": "remind"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sealed := sealedBackup(t, core.BackupPayload{
		Config: core.Document{
			"connections": []any{core.Document{"id": "aaa", "name": "A", "baseURL": "http://127.0.0.1:9991/v1", "protocols": []any{"chat"}}},
			"models":      []any{},
		},
		Credentials: map[string]string{"conn:aaa": "new-a-key"},
	})
	if _, err := s.importBackup(context.Background(), importBackupRequest(sealed, "replace", false)); err != nil {
		t.Fatalf("importBackup: %v", err)
	}
	d, _, err := s.Store.Read()
	if err != nil {
		t.Fatal(err)
	}
	rows := core.Rows(d["connections"])
	if len(rows) != 1 || core.Object(rows[0])["id"] != "aaa" {
		t.Fatalf("replace did not remove connection bbb: %v", d["connections"])
	}
	ref := core.String(core.Object(rows[0])["apiKeyRef"])
	value, _ := s.Keys.Get(ref)
	if ref == "" || ref == "a-ref" || value != "new-a-key" {
		t.Fatalf("replaced connection did not get the imported credential: %q", ref)
	}
	if value, _ := s.Keys.Get("a-ref"); value != "" {
		t.Fatalf("orphan credential a-ref survived replace: %q", value)
	}
	if value, _ := s.Keys.Get("b-ref"); value != "" {
		t.Fatalf("orphan credential b-ref survived replace: %q", value)
	}
	if d["budget"] != nil {
		t.Fatalf("replace did not clear budget: %v", d["budget"])
	}
}

func TestImportPreviewAndWrongPassphraseHaveNoSideEffects(t *testing.T) {
	keys := testKeys{}
	s := newConfigPanelTestService(t, keys)
	seedLegacyConnection(t, s, keys, "legacy-ref")
	_, revBefore, err := s.Store.Read()
	if err != nil {
		t.Fatal(err)
	}
	sealed := sealedBackup(t, core.BackupPayload{
		Config: core.Document{
			"connections": []any{core.Document{"id": "legacy", "name": "Legacy", "baseURL": "http://127.0.0.1:9999/v1", "protocols": []any{"chat"}}},
			"models":      []any{},
		},
		Credentials: map[string]string{"conn:legacy": "new-imported-key"},
	})

	out, err := s.importBackup(context.Background(), importBackupRequest(sealed, "", true))
	if err != nil {
		t.Fatalf("preview import: %v", err)
	}
	if out["preview"] != true || out["ok"] != true {
		t.Fatalf("unexpected preview reply: %v", out)
	}
	summary := out["summary"].(core.BackupSummary)
	if summary.ConnectionCount != 1 || summary.CredentialCount != 1 {
		t.Fatalf("unexpected preview summary: %v", summary)
	}

	wrong := importBackupRequest(sealed, "merge", false)
	wrong["passphrase"] = "definitely-wrong-pass"
	if _, err := s.importBackup(context.Background(), wrong); errors.Is(err, core.ErrBackupWrongPassphrase) == false {
		t.Fatalf("wrong passphrase error = %v", err)
	}

	d, revAfter, err := s.Store.Read()
	if err != nil || revAfter != revBefore {
		t.Fatalf("a rejected import changed the store: %v %v", revAfter, err)
	}
	if len(core.Rows(d["connections"])) != 1 || core.String(core.Object(core.Rows(d["connections"])[0])["name"]) != "Legacy" {
		t.Fatalf("a rejected import changed connections: %v", d["connections"])
	}
	for ref := range keys {
		if keys[ref] != "old-local-key" {
			t.Fatalf("a rejected import changed credentials: %v", keys)
		}
	}
}

func TestImportRejectsMalformedAndOversizedPayloads(t *testing.T) {
	s := newConfigPanelTestService(t, testKeys{})
	cases := []struct {
		name  string
		input core.Document
		code  string
	}{
		{"missing passphrase", core.Document{"dataBase64": "AAAA"}, "backup_wrong_passphrase"},
		{"empty payload", core.Document{"passphrase": backupTestPassphrase}, "backup_invalid_format"},
		{"bad base64", core.Document{"passphrase": backupTestPassphrase, "dataBase64": "!!!not-base64!!!"}, "backup_invalid_format"},
		{"not an envelope", core.Document{"passphrase": backupTestPassphrase, "dataBase64": base64.StdEncoding.EncodeToString([]byte("plain junk"))}, "backup_invalid_format"},
		{"invalid mode", core.Document{"passphrase": backupTestPassphrase, "dataBase64": base64.StdEncoding.EncodeToString([]byte("plain junk")), "mode": "upsert"}, "backup_invalid_format"},
		{"oversized", core.Document{"passphrase": backupTestPassphrase, "dataBase64": strings.Repeat("A", backupMaxBase64Bytes+1)}, "backup_too_large"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := s.importBackup(context.Background(), tc.input)
			if core.ErrorCode(err) != tc.code {
				t.Fatalf("got %v, want %s", err, tc.code)
			}
		})
	}
	// The oversize and malformed checks must run before any store mutation.
	d, _, err := s.Store.Read()
	if err != nil || len(core.Rows(d["connections"])) != 0 {
		t.Fatalf("rejected imports modified the store: %v %v", d, err)
	}
}

func TestImportInvalidConfigRollsBackStagedCredentials(t *testing.T) {
	keys := testKeys{}
	s := newConfigPanelTestService(t, keys)
	seedLegacyConnection(t, s, keys, "legacy-ref")
	_, revBefore, err := s.Store.Read()
	if err != nil {
		t.Fatal(err)
	}
	// The proxy URL is not validated by the sanitizer, so it reaches Validate
	// only at import time; the import must then discard the staged credential.
	sealed := sealedBackup(t, core.BackupPayload{
		Config: core.Document{
			"connections":         []any{core.Document{"id": "legacy", "name": "Legacy", "baseURL": "http://127.0.0.1:9999/v1", "protocols": []any{"chat"}}},
			"models":              []any{},
			core.ProxySettingsKey: core.Document{"enabled": true, "url": "http://bad host:8080"},
		},
		Credentials: map[string]string{"conn:legacy": "new-imported-key"},
	})
	if _, err := s.importBackup(context.Background(), importBackupRequest(sealed, "merge", false)); core.ErrorCode(err) != "invalid_proxy_url" {
		t.Fatalf("invalid proxy URL not rejected: %v", err)
	}
	d, revAfter, err := s.Store.Read()
	if err != nil || revAfter != revBefore {
		t.Fatalf("a rejected import changed the store: %v %v", revAfter, err)
	}
	if row := core.Object(core.Rows(d["connections"])[0]); row["apiKeyRef"] != "legacy-ref" {
		t.Fatalf("a rejected import rewrote the connection reference: %v", row)
	}
	for ref := range keys {
		if keys[ref] != "old-local-key" {
			t.Fatalf("a rejected import left a staged credential behind: %v", keys)
		}
	}
}

func TestExportImportRoundTripBetweenServices(t *testing.T) {
	keys := testKeys{"legacy-ref": "legacy-secret-value", "translation-" + strings.Repeat("a", 64): "translation-secret-value"}
	source := newConfigPanelTestService(t, keys)
	source.ExportDir = t.TempDir()
	_, rev, err := source.Store.Read()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = source.Store.Update(rev, func(d core.Document) error {
		d["connections"] = []any{core.Document{"id": "legacy", "name": "Legacy", "baseURL": "http://127.0.0.1:9999/v1", "apiKeyRef": "legacy-ref", "protocols": []any{"chat"}}}
		d["models"] = []any{core.Document{"id": "legacy-model", "connectionId": "legacy", "protocol": "responses", "contextWindow": 32000, "tools": true}}
		d["translation"] = core.Document{"enabled": true, "provider": "bing", "targetLanguage": "zh", "apiKeyRef": "translation-" + strings.Repeat("a", 64)}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	out, err := source.exportBackup(context.Background(), core.Document{"passphrase": backupTestPassphrase, "saveToFile": true})
	if err != nil {
		t.Fatalf("exportBackup: %v", err)
	}
	if out["ok"] != true {
		t.Fatalf("export reported failure: %v", out)
	}
	summary := out["summary"].(core.BackupSummary)
	if summary.ConnectionCount != 1 || summary.ModelCount != 1 || summary.CredentialCount != 2 {
		t.Fatalf("unexpected export summary: %v", summary)
	}
	savedPath := core.String(out["savedPath"])
	if savedPath == "" || !strings.HasPrefix(savedPath, source.ExportDir) || !strings.HasSuffix(savedPath, ".kwp") {
		t.Fatalf("unexpected savedPath: %q", savedPath)
	}
	if info, statErr := os.Stat(savedPath); statErr != nil || info.Size() == 0 {
		t.Fatalf("saved export file missing: %v", statErr)
	}
	// The exported file must never contain a plaintext credential.
	rawFile, err := os.ReadFile(savedPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"legacy-secret-value", "translation-secret-value"} {
		if strings.Contains(string(rawFile), secret) {
			t.Fatalf("exported file leaked %q", secret)
		}
	}

	// Import into a fresh installation: new store, empty credential store.
	target := newConfigPanelTestService(t, testKeys{})
	reply, err := target.importBackup(context.Background(), core.Document{
		"passphrase": backupTestPassphrase,
		"dataBase64": core.String(out["dataBase64"]),
		"mode":       "merge",
	})
	if err != nil {
		t.Fatalf("importBackup: %v", err)
	}
	if reply["ok"] != true {
		t.Fatalf("import reported failure: %v", reply)
	}
	d, _, err := target.Store.Read()
	if err != nil {
		t.Fatal(err)
	}
	rows := core.Rows(d["connections"])
	if len(rows) != 1 || core.Object(rows[0])["id"] != "legacy" {
		t.Fatalf("connection did not migrate: %v", d["connections"])
	}
	connRef := core.String(core.Object(rows[0])["apiKeyRef"])
	if value, _ := target.Keys.Get(connRef); value != "legacy-secret-value" {
		t.Fatalf("connection credential did not migrate: %q", value)
	}
	tr := core.Object(d["translation"])
	trRef := core.String(tr["apiKeyRef"])
	if value, _ := target.Keys.Get(trRef); value != "translation-secret-value" {
		t.Fatalf("translation credential did not migrate: %q", value)
	}
	if len(core.Rows(d["models"])) != 1 {
		t.Fatalf("models did not migrate: %v", d["models"])
	}
	if core.ReadProxySettings(d).Enabled {
		t.Fatalf("proxy state invented during migration: %v", d[core.ProxySettingsKey])
	}
}

func TestBackupImportViaHTTPHappyPath(t *testing.T) {
	s := newConfigPanelTestService(t, testKeys{})
	sealed := sealedBackup(t, core.BackupPayload{
		Config: core.Document{
			"connections": []any{core.Document{"id": "legacy", "name": "Legacy", "baseURL": "http://127.0.0.1:9999/v1", "protocols": []any{"chat"}}},
			"models":      []any{},
		},
		Credentials: map[string]string{"conn:legacy": "imported-synthetic-key"},
	})
	out := callConfigPanel(t, s, http.MethodPost, "/api/backup/import", importBackupRequest(sealed, "merge", false), http.StatusOK)
	if out["ok"] != true {
		t.Fatalf("unexpected HTTP reply: %v", out)
	}
	state := core.Object(out["state"])
	rows := core.Rows(core.Object(state["connections"])["saved"])
	if len(rows) != 1 {
		t.Fatalf("imported state missing the connection: %v", state["connections"])
	}
}

func TestBackupExportRequiresUsablePassphrase(t *testing.T) {
	s := newConfigPanelTestService(t, testKeys{})
	_, err := s.exportBackup(context.Background(), core.Document{"passphrase": "12345"})
	if core.ErrorCode(err) != "backup_passphrase_too_short" {
		t.Fatalf("short passphrase not rejected: %v", err)
	}
	if _, err := s.exportBackup(context.Background(), core.Document{}); core.ErrorCode(err) != "backup_passphrase_too_short" {
		t.Fatalf("missing passphrase not rejected: %v", err)
	}
}

func TestBackupExportWritesFallbackDirectory(t *testing.T) {
	dir := t.TempDir()
	s := newConfigPanelTestService(t, testKeys{})
	s.ExportDir = filepath.Join(dir, "missing-subdir") // stat fails -> StateDir fallback
	out, err := s.exportBackup(context.Background(), core.Document{"passphrase": backupTestPassphrase, "saveToFile": true})
	if err != nil {
		t.Fatalf("exportBackup: %v", err)
	}
	if saved := core.String(out["savedPath"]); saved == "" || !strings.HasPrefix(saved, s.StateDir) {
		t.Fatalf("export did not fall back to the state directory: %q", saved)
	}
}

func TestBackupMergeBindsCredentialsToEndpointAndPreview(t *testing.T) {
	keys := testKeys{"OTHER_KEY": "unrelated"}
	s := newConfigPanelTestService(t, keys)
	seedLegacyConnection(t, s, keys, "legacy-ref")
	sealed := sealedBackup(t, core.BackupPayload{Config: core.Document{"connections": []any{core.Document{"id": "legacy", "name": "Updated", "baseURL": "https://other.invalid/v1", "apiKeyEnv": "OTHER_KEY", "protocols": []any{"responses"}}}, "models": []any{}}})
	in := importBackupRequest(sealed, "merge", true)
	ctx := context.Background()
	preview, err := s.importBackup(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	in["preview"] = false
	in["revision"] = preview["revision"]
	_, rev, err := s.Store.Update(core.String(in["revision"]), func(d core.Document) error { d["testVersion"] = 1; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.importBackup(ctx, in); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("stale preview: %v", err)
	}
	in["revision"] = rev
	if _, err := s.importBackup(ctx, in); err != nil {
		t.Fatal(err)
	}
	next, _, _ := s.Store.Read()
	if got, err := credentialFor(findConnection(next, "legacy"), s.Keys); err != nil || got != "" {
		t.Fatal("import bound a local credential to a changed endpoint")
	}
}

func TestBackupRefusesUnsafeNamesAndLocalReferences(t *testing.T) {
	s := newConfigPanelTestService(t, testKeys{})
	s.ExportDir = t.TempDir()
	for _, name := range []string{"../escape.kwp", `..\escape.kwp`, "/absolute.kwp", `X:\a.kwp`} {
		if _, err := s.writePrivateNamedExport(name, nil); err == nil {
			t.Fatal("unsafe filename accepted")
		}
	}
	p := core.BackupPayload{Config: core.Document{"connections": []any{}, "models": []any{}}, Credentials: map[string]string{"conn:absent": "value"}}
	if validatePortableBackup(p) == nil {
		t.Fatal("accepted a credential for an unrelated local row")
	}
	p.Credentials = nil
	p.Config["translation"] = core.Document{"apiKeyEnv": "translation-" + strings.Repeat("a", 64)}
	if validatePortableBackup(p) == nil {
		t.Fatal("accepted an indirect local key reference")
	}
}

func TestBackupConcurrentPublicationDoesNotOverwrite(t *testing.T) {
	s := newConfigPanelTestService(t, testKeys{})
	s.ExportDir = t.TempDir()
	files := make(chan string, 3)
	for _, text := range []string{"a", "b", "c"} {
		go func() {
			name, err := s.writePrivateNamedExport("same.kwp", []byte(text))
			if err != nil {
				t.Error(err)
			}
			files <- name
		}()
	}
	seen := map[string]bool{}
	for range 3 {
		data, err := os.ReadFile(<-files)
		if err != nil {
			t.Fatal(err)
		}
		seen[string(data)] = true
	}
	if !seen["a"] || !seen["b"] || !seen["c"] {
		t.Fatal("export overwritten")
	}
	if entries, err := os.ReadDir(s.ExportDir); err != nil || len(entries) != 3 {
		t.Fatal("stray temporary file")
	}
}
