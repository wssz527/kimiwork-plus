package core

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func sampleBackupPayload() BackupPayload {
	doc := Document{
		"connections": []any{
			Document{
				"id":          "openai",
				"name":        "OpenAI",
				"baseURL":     "https://api.openai.com/v1",
				"apiKeyEnv":   "KIMI_WORK_OPENAI_KEY",
				"apiKeyRef":   "local-macos-keychain-ref",
				"apiKey":      "stray-plaintext-must-be-stripped",
				"protocols":   []any{ConnectionProtocolResponses},
				"proxyPolicy": ProxyPolicyProxy,
			},
			Document{
				"id":          "local-ollama",
				"name":        "Ollama",
				"baseURL":     "http://127.0.0.1:11434/v1",
				"apiKeyEnv":   "KIMI_WORK_LOCAL_OLLAMA_KEY",
				"protocols":   []any{ConnectionProtocolChat},
				"proxyPolicy": ProxyPolicyDirect,
			},
		},
		"models": []any{
			Document{
				"id":            "gpt-5",
				"connectionId":  "openai",
				"protocol":      "responses",
				"contextWindow": float64(128000),
				"tools":         true,
			},
		},
		"subagents": Document{"mode": "force", "model": "gpt-5"},
		"translation": Document{
			"enabled":        true,
			"provider":       "custom",
			"targetLanguage": "zh",
			"view":           "translated",
			"customEndpoint": "https://api.openai.com/v1/chat/completions",
			"apiKeyEnv":      "KIMI_WORK_TRANSLATION_API_KEY",
			"apiKeyRef":      "translation-local-ref",
		},
		"budget": Document{
			"enabled":  true,
			"currency": "USD",
			"daily":    Document{"limit": float64(10), "action": "remind"},
		},
		ProxySettingsKey:       Document{"enabled": true, "url": "http://proxyuser:proxypass@127.0.0.1:7890"},
		ResilienceSettingsKey:  Document{"enabled": true, "retryTransient": true, "notifyErrors": true},
		SidebarMenuSettingsKey: Document{"enabled": true},
		"integrationMode":      IntegrationModeGateway,
		AutoTakeoverKey:        false,
		"nonPortableMachineId": "mac-studio-local-only",
	}
	return BackupPayload{
		SchemaVersion: BackupSchemaVersion,
		ExportedAt:    "2026-04-01T12:00:00Z",
		AppVersion:    "1.2.0-preview.1",
		Config:        doc,
		Credentials: map[string]string{
			"KIMI_WORK_OPENAI_KEY":          "sk-live-secret-openai-999999",
			"KIMI_WORK_TRANSLATION_API_KEY": "sk-live-secret-trans-888888",
		},
	}
}

func TestBackupSealOpenRoundTripAndSanitization(t *testing.T) {
	payload := sampleBackupPayload()
	const pass = "MacToWindows#2026"

	sealed, err := SealBackup(pass, payload)
	if err != nil {
		t.Fatalf("SealBackup: %v", err)
	}

	// Verify envelope metadata and zero plaintext secret leakage.
	var env BackupEnvelope
	if err := json.Unmarshal(sealed, &env); err != nil {
		t.Fatalf("unmarshal envelope: %v", err)
	}
	if env.Magic != BackupMagic || env.Version != 1 || env.KDF != BackupKDF || env.Iterations != BackupKDFIterations {
		t.Fatalf("unexpected envelope header: %+v", env)
	}
	salt, err := base64.StdEncoding.DecodeString(env.Salt)
	if err != nil || len(salt) != 16 {
		t.Fatalf("salt len=%d err=%v", len(salt), err)
	}
	nonce, err := base64.StdEncoding.DecodeString(env.Nonce)
	if err != nil || len(nonce) != 12 {
		t.Fatalf("nonce len=%d err=%v", len(nonce), err)
	}
	for _, secret := range []string{
		"sk-live-secret-openai-999999",
		"sk-live-secret-trans-888888",
		"proxypass",
		"api.openai.com",
		"mac-studio-local-only",
	} {
		if bytes.Contains(sealed, []byte(secret)) {
			t.Fatalf("sealed envelope leaked plaintext %q", secret)
		}
	}

	// Fresh salt/nonce on second seal.
	sealed2, err := SealBackup(pass, payload)
	if err != nil {
		t.Fatalf("second SealBackup: %v", err)
	}
	if bytes.Equal(sealed, sealed2) {
		t.Fatal("two seals produced identical ciphertext")
	}

	// Open with correct passphrase.
	opened, err := OpenBackup(pass, sealed)
	if err != nil {
		t.Fatalf("OpenBackup: %v", err)
	}
	if opened.SchemaVersion != BackupSchemaVersion || opened.AppVersion != "1.2.0-preview.1" || opened.ExportedAt != "2026-04-01T12:00:00Z" {
		t.Fatalf("metadata mismatch: %+v", opened)
	}
	if opened.Credentials["KIMI_WORK_OPENAI_KEY"] != "sk-live-secret-openai-999999" ||
		opened.Credentials["KIMI_WORK_TRANSLATION_API_KEY"] != "sk-live-secret-trans-888888" {
		t.Fatalf("credentials mismatch: %+v", opened.Credentials)
	}

	// Portable fields retained, non-migratable & machine-local refs stripped.
	if _, exists := opened.Config["nonPortableMachineId"]; exists {
		t.Fatal("non-portable top-level field survived sanitization")
	}
	if err := Validate(opened.Config); err != nil {
		t.Fatalf("restored config failed Validate: %v", err)
	}
	conn0 := Object(Rows(opened.Config["connections"])[0])
	if _, hasRef := conn0["apiKeyRef"]; hasRef {
		t.Fatal("connection apiKeyRef survived sanitization")
	}
	if _, hasKey := conn0["apiKey"]; hasKey {
		t.Fatal("connection plaintext apiKey survived sanitization")
	}
	if ConnectionProxyPolicy(conn0) != ProxyPolicyProxy {
		t.Fatalf("connection proxyPolicy lost: %#v", conn0)
	}
	tr := Object(opened.Config["translation"])
	if _, hasRef := tr["apiKeyRef"]; hasRef {
		t.Fatal("translation apiKeyRef survived sanitization")
	}
	if got := ReadProxySettings(opened.Config); !got.Enabled || got.URL != "http://proxyuser:proxypass@127.0.0.1:7890" {
		t.Fatalf("restored proxy settings = %+v", got)
	}
	if got := ReadResilienceSettings(opened.Config); !got.Enabled || !got.RetryTransient || !got.NotifyErrors {
		t.Fatalf("restored resilience = %+v", got)
	}
	if got := ReadSidebarMenuSettings(opened.Config); !got.Enabled {
		t.Fatalf("restored sidebarMenu = %+v", got)
	}
	if AutoTakeover(opened.Config) {
		t.Fatal("autoTakeover=false was not preserved")
	}

	// Summary must never expose plaintext API keys or raw proxy password.
	summary := SummarizeBackup(opened)
	if summary.ConnectionCount != 2 || summary.ModelCount != 1 || summary.CredentialCount != 2 ||
		!summary.HasTranslation || !summary.HasBudget || !summary.HasSubagents ||
		!summary.ProxyEnabled || !summary.ResilienceEnabled || !summary.SidebarMenuEnabled ||
		summary.ProxyURLMasked != "http://***:***@127.0.0.1:7890" {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	summaryJSON, _ := json.Marshal(summary)
	for _, secret := range []string{"sk-live-secret", "proxyuser", "proxypass"} {
		if strings.Contains(string(summaryJSON), secret) {
			t.Fatalf("summary leaked %q: %s", secret, summaryJSON)
		}
	}
}

func TestBackupErrorsAndTamperDetection(t *testing.T) {
	payload := sampleBackupPayload()

	// Passphrase length check (< 6 runes rejected, >= 6 Unicode runes accepted).
	for _, short := range []string{"", "12345", "短口令一二", "          ", "aaaaaaaaaa", "123456"} {
		if _, err := SealBackup(short, payload); ErrorCode(err) != "backup_passphrase_too_short" {
			t.Fatalf("SealBackup(%q) = %v, want backup_passphrase_too_short", short, err)
		}
	}
	sealed, err := SealBackup("密码测试一二三四五六", payload)
	if err != nil {
		t.Fatalf("10-rune Unicode passphrase failed: %v", err)
	}
	if _, err := OpenBackup("密码测试一二三四五六", sealed); err != nil {
		t.Fatalf("OpenBackup with 10-rune Unicode passphrase failed: %v", err)
	}

	// Wrong passphrase (both short and long).
	for _, wrong := range []string{"wrong", "wrong-passphrase-123"} {
		if _, err := OpenBackup(wrong, sealed); ErrorCode(err) != "backup_wrong_passphrase" {
			t.Fatalf("OpenBackup(%q) = %v, want backup_wrong_passphrase", wrong, err)
		}
	}

	// Tampered ciphertext, salt, nonce, or AAD header (iterations).
	var baseEnv BackupEnvelope
	if err := json.Unmarshal(sealed, &baseEnv); err != nil {
		t.Fatal(err)
	}

	tamperCases := []struct {
		name   string
		mutate func(*BackupEnvelope)
		want   string
	}{
		{
			name: "flipped ciphertext bit",
			mutate: func(e *BackupEnvelope) {
				b, _ := base64.StdEncoding.DecodeString(e.Ciphertext)
				b[0] ^= 0x01
				e.Ciphertext = base64.StdEncoding.EncodeToString(b)
			},
			want: "backup_wrong_passphrase",
		},
		{
			name: "flipped salt bit",
			mutate: func(e *BackupEnvelope) {
				b, _ := base64.StdEncoding.DecodeString(e.Salt)
				b[0] ^= 0x01
				e.Salt = base64.StdEncoding.EncodeToString(b)
			},
			want: "backup_wrong_passphrase",
		},
		{
			name: "flipped nonce bit",
			mutate: func(e *BackupEnvelope) {
				b, _ := base64.StdEncoding.DecodeString(e.Nonce)
				b[0] ^= 0x01
				e.Nonce = base64.StdEncoding.EncodeToString(b)
			},
			want: "backup_wrong_passphrase",
		},
		{
			name: "tampered iterations AAD",
			mutate: func(e *BackupEnvelope) {
				e.Iterations = 100001
			},
			want: "backup_wrong_passphrase",
		},
		{
			name: "wrong magic",
			mutate: func(e *BackupEnvelope) {
				e.Magic = "OTHER-V1"
			},
			want: "backup_invalid_format",
		},
		{
			name: "wrong version",
			mutate: func(e *BackupEnvelope) {
				e.Version = 2
			},
			want: "backup_invalid_format",
		},
		{
			name: "wrong kdf",
			mutate: func(e *BackupEnvelope) {
				e.KDF = "scrypt"
			},
			want: "backup_invalid_format",
		},
		{
			name: "iterations too low",
			mutate: func(e *BackupEnvelope) {
				e.Iterations = 10
			},
			want: "backup_invalid_format",
		},
		{
			name: "bad salt length",
			mutate: func(e *BackupEnvelope) {
				e.Salt = base64.StdEncoding.EncodeToString([]byte("short"))
			},
			want: "backup_invalid_format",
		},
		{
			name: "bad nonce length",
			mutate: func(e *BackupEnvelope) {
				e.Nonce = base64.StdEncoding.EncodeToString([]byte("short"))
			},
			want: "backup_invalid_format",
		},
	}
	for _, tc := range tamperCases {
		t.Run(tc.name, func(t *testing.T) {
			env := baseEnv
			tc.mutate(&env)
			raw, _ := json.Marshal(env)
			if _, err := OpenBackup("密码测试一二三四五六", raw); ErrorCode(err) != tc.want {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}

	// Non-JSON / empty / oversized input.
	if _, err := OpenBackup("密码测试一二三四五六", nil); ErrorCode(err) != "backup_invalid_format" {
		t.Fatalf("empty input = %v", err)
	}
	if _, err := OpenBackup("密码测试一二三四五六", []byte("{not-json")); ErrorCode(err) != "backup_invalid_format" {
		t.Fatalf("malformed json = %v", err)
	}
	oversized := bytes.Repeat([]byte("A"), BackupMaxBytes+1)
	if _, err := OpenBackup("密码测试一二三四五六", oversized); ErrorCode(err) != "backup_too_large" {
		t.Fatalf("oversized OpenBackup = %v, want backup_too_large", err)
	}
	hugePayload := BackupPayload{
		SchemaVersion: BackupSchemaVersion,
		Config:        Document{"connections": []any{}, "models": []any{}},
		Credentials:   map[string]string{"BIG": strings.Repeat("x", BackupMaxBytes)},
	}
	if _, err := SealBackup("valid-passphrase", hugePayload); ErrorCode(err) != "backup_too_large" {
		t.Fatalf("oversized SealBackup = %v, want backup_too_large", err)
	}
}

func TestRejectAmbiguousBackupJSON(t *testing.T) {
	for _, input := range []string{`{"magic":"a","magic":"b"}`, `{"magic":"a"} {}`, `{"unexpected":"field"}`, `{"magic":` + strings.Repeat("[", 40) + strings.Repeat("]", 40) + `}`} {
		var env BackupEnvelope
		if decodeBackupJSON([]byte(input), &env) {
			t.Fatal("malformed backup accepted")
		}
	}
}
