package core

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	BackupMagic           = "KWP-BACKUP-V1"
	BackupSchemaVersion   = 1
	BackupEnvelopeVersion = 1
	BackupKDF             = "pbkdf2-sha256"
	BackupKDFIterations   = 600000
	BackupMinPassphrase   = 10
	BackupMaxBytes        = 4 << 20

	backupSaltBytes     = 16
	backupNonceBytes    = 12
	backupKeyBytes      = 32
	backupMinIterations = 100000
	backupMaxIterations = 1200000
)

var (
	ErrBackupPassphraseTooShort = errors.New("backup_passphrase_too_short")
	ErrBackupTooLarge           = errors.New("backup_too_large")
	ErrBackupInvalidFormat      = errors.New("backup_invalid_format")
	ErrBackupWrongPassphrase    = errors.New("backup_wrong_passphrase")
)

var portableBackupKeys = []string{
	"connections",
	"models",
	"subagents",
	"translation",
	"budget",
	"context",
	"kernelTuning",
	ProxySettingsKey,
	ResilienceSettingsKey,
	SidebarMenuSettingsKey,
	PromptPredictionKey,
	ExtBridgeSettingsKey,
	"integrationMode",
	AutoTakeoverKey,
	KimiK3CompatibilityKey,
}

type BackupPayload struct {
	SchemaVersion int               `json:"schemaVersion"`
	ExportedAt    string            `json:"exportedAt"`
	AppVersion    string            `json:"appVersion,omitempty"`
	Config        Document          `json:"config"`
	Credentials   map[string]string `json:"credentials"`
}

type BackupEnvelope struct {
	Magic      string `json:"magic"`
	Version    int    `json:"version"`
	KDF        string `json:"kdf"`
	Iterations int    `json:"iterations"`
	Salt       string `json:"salt"`
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ciphertext"`
}

type BackupSummary struct {
	SchemaVersion           int    `json:"schemaVersion"`
	ExportedAt              string `json:"exportedAt,omitempty"`
	AppVersion              string `json:"appVersion,omitempty"`
	ConnectionCount         int    `json:"connectionCount"`
	ModelCount              int    `json:"modelCount"`
	CredentialCount         int    `json:"credentialCount"`
	IntegrationMode         string `json:"integrationMode"`
	HasTranslation          bool   `json:"hasTranslation"`
	HasBudget               bool   `json:"hasBudget"`
	HasSubagents            bool   `json:"hasSubagents"`
	ProxyEnabled            bool   `json:"proxyEnabled"`
	ProxyURLMasked          string `json:"proxyUrlMasked,omitempty"`
	ResilienceEnabled       bool   `json:"resilienceEnabled"`
	PromptPredictionEnabled bool   `json:"promptPredictionEnabled"`
	SidebarMenuEnabled      bool   `json:"sidebarMenuEnabled"`
}

// SanitizeBackupConfig extracts only portable configuration fields and strips
// machine-local credential handles or stray plaintext keys so a backup can move
// cleanly between macOS and Windows.
func SanitizeBackupConfig(d Document) Document {
	out := Document{}
	if d == nil {
		return out
	}
	for _, key := range portableBackupKeys {
		val, exists := d[key]
		if !exists || val == nil {
			continue
		}
		switch key {
		case "connections":
			out[key] = sanitizeBackupConnections(val)
		case "translation":
			if tr := Object(cloneValue(val)); tr != nil {
				delete(tr, "apiKeyRef")
				delete(tr, "apiKey")
				out[key] = tr
			}
		case ProxySettingsKey:
			if pr := Object(cloneValue(val)); pr != nil {
				delete(pr, "urlRef")
				out[key] = pr
			}
		default:
			out[key] = cloneValue(val)
		}
	}
	return out
}

func sanitizeBackupConnections(raw any) []any {
	rows := Rows(raw)
	if rows == nil {
		return []any{}
	}
	out := make([]any, 0, len(rows))
	for _, item := range rows {
		conn := Object(cloneValue(item))
		if conn == nil {
			continue
		}
		delete(conn, "apiKeyRef")
		delete(conn, "providerLoginRef")
		delete(conn, "apiKey")
		out = append(out, conn)
	}
	return out
}

func backupAAD(env BackupEnvelope) []byte {
	return []byte(fmt.Sprintf("%s:%d:%s:%d:%s", env.Magic, env.Version, env.KDF, env.Iterations, env.Salt))
}

// SealBackup encrypts a sanitized BackupPayload into a .kwp JSON envelope
// protected with PBKDF2-SHA256 (600,000 iterations) and AES-256-GCM.
func SealBackup(passphrase string, payload BackupPayload) ([]byte, error) {
	trimmed := strings.TrimSpace(passphrase)
	first, _ := utf8.DecodeRuneInString(trimmed)
	if utf8.RuneCountInString(trimmed) < BackupMinPassphrase || strings.Trim(trimmed, string(first)) == "" {
		return nil, ErrBackupPassphraseTooShort
	}
	sealed := BackupPayload{
		SchemaVersion: payload.SchemaVersion,
		ExportedAt:    strings.TrimSpace(payload.ExportedAt),
		AppVersion:    strings.TrimSpace(payload.AppVersion),
		Config:        SanitizeBackupConfig(payload.Config),
		Credentials:   map[string]string{},
	}
	if sealed.SchemaVersion == 0 {
		sealed.SchemaVersion = BackupSchemaVersion
	}
	if sealed.SchemaVersion != BackupSchemaVersion {
		return nil, ErrBackupInvalidFormat
	}
	if sealed.ExportedAt == "" {
		sealed.ExportedAt = time.Now().UTC().Format(time.RFC3339)
	}
	for k, v := range payload.Credentials {
		if strings.TrimSpace(k) != "" && v != "" {
			sealed.Credentials[k] = v
		}
	}

	plaintext, err := json.Marshal(sealed)
	if err != nil {
		return nil, ErrBackupInvalidFormat
	}
	if len(plaintext) > BackupMaxBytes {
		return nil, ErrBackupTooLarge
	}

	defer clear(plaintext)
	salt := make([]byte, backupSaltBytes)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	nonce := make([]byte, backupNonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}

	key, err := pbkdf2.Key(sha256.New, passphrase, salt, BackupKDFIterations, backupKeyBytes)
	if err != nil {
		return nil, err
	}
	defer clear(key)

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	env := BackupEnvelope{
		Magic:      BackupMagic,
		Version:    BackupEnvelopeVersion,
		KDF:        BackupKDF,
		Iterations: BackupKDFIterations,
		Salt:       base64.StdEncoding.EncodeToString(salt),
		Nonce:      base64.StdEncoding.EncodeToString(nonce),
	}
	ciphertext := gcm.Seal(nil, nonce, plaintext, backupAAD(env))
	env.Ciphertext = base64.StdEncoding.EncodeToString(ciphertext)

	encoded, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return nil, err
	}
	encoded = append(encoded, '\n')
	if len(encoded) > BackupMaxBytes {
		return nil, ErrBackupTooLarge
	}
	return encoded, nil
}

func decodeBackupJSON(data []byte, dest any) bool {
	if !utf8.Valid(data) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	var visit func(int) bool
	visit = func(depth int) bool {
		if depth > 32 {
			return false
		}
		token, err := dec.Token()
		if err != nil {
			return false
		}
		switch token {
		case json.Delim('{'):
			keys := map[string]bool{}
			for dec.More() {
				k, err := dec.Token()
				key, ok := k.(string)
				if depth == 0 {
					key = strings.ToLower(key)
				}
				if err != nil || !ok || keys[key] {
					return false
				}
				keys[key] = true
				if !visit(depth + 1) {
					return false
				}
			}
		case json.Delim('['):
			for dec.More() {
				if !visit(depth + 1) {
					return false
				}
			}
		default:
			return true
		}
		_, err = dec.Token()
		return err == nil
	}
	if !visit(0) {
		return false
	}
	if _, err := dec.Token(); err != io.EOF {
		return false
	}
	dec = json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	return dec.Decode(dest) == nil
}

// OpenBackup validates and decrypts a .kwp JSON envelope with passphrase.
func OpenBackup(passphrase string, raw []byte) (BackupPayload, error) {
	if len(raw) == 0 {
		return BackupPayload{}, ErrBackupInvalidFormat
	}
	if len(raw) > BackupMaxBytes {
		return BackupPayload{}, ErrBackupTooLarge
	}

	var env BackupEnvelope
	if !decodeBackupJSON(raw, &env) {
		return BackupPayload{}, ErrBackupInvalidFormat
	}
	if env.Magic != BackupMagic || env.Version != BackupEnvelopeVersion || env.KDF != BackupKDF {
		return BackupPayload{}, ErrBackupInvalidFormat
	}
	if env.Iterations < backupMinIterations || env.Iterations > backupMaxIterations {
		return BackupPayload{}, ErrBackupInvalidFormat
	}
	salt, err := base64.StdEncoding.DecodeString(env.Salt)
	if err != nil || len(salt) != backupSaltBytes {
		return BackupPayload{}, ErrBackupInvalidFormat
	}
	nonce, err := base64.StdEncoding.DecodeString(env.Nonce)
	if err != nil || len(nonce) != backupNonceBytes {
		return BackupPayload{}, ErrBackupInvalidFormat
	}
	ciphertext, err := base64.StdEncoding.DecodeString(env.Ciphertext)
	if err != nil || len(ciphertext) < 16 {
		return BackupPayload{}, ErrBackupInvalidFormat
	}

	key, err := pbkdf2.Key(sha256.New, passphrase, salt, env.Iterations, backupKeyBytes)
	if err != nil {
		return BackupPayload{}, err
	}
	defer clear(key)

	block, err := aes.NewCipher(key)
	if err != nil {
		return BackupPayload{}, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return BackupPayload{}, err
	}

	plaintext, err := gcm.Open(nil, nonce, ciphertext, backupAAD(env))
	if err != nil {
		return BackupPayload{}, ErrBackupWrongPassphrase
	}

	defer clear(plaintext)
	var payload BackupPayload
	if !decodeBackupJSON(plaintext, &payload) {
		return BackupPayload{}, ErrBackupInvalidFormat
	}
	if payload.SchemaVersion != BackupSchemaVersion {
		return BackupPayload{}, ErrBackupInvalidFormat
	}
	if payload.Config == nil {
		return BackupPayload{}, ErrBackupInvalidFormat
	}
	for field := range payload.Config {
		if !slices.Contains(portableBackupKeys, field) {
			return BackupPayload{}, ErrBackupInvalidFormat
		}
	}
	if payload.Credentials == nil {
		payload.Credentials = map[string]string{}
	}
	return payload, nil
}

// SummarizeBackup returns a non-sensitive preview of a decrypted backup payload.
// Plaintext API keys and proxy credentials are never included.
func SummarizeBackup(payload BackupPayload) BackupSummary {
	cfg := payload.Config
	proxy := ReadProxySettings(cfg)
	resilience := ReadResilienceSettings(cfg)
	sidebar := ReadSidebarMenuSettings(cfg)

	credCount := 0
	for k, v := range payload.Credentials {
		if strings.TrimSpace(k) != "" && v != "" {
			credCount++
		}
	}

	hasTranslation := false
	if tr, err := TranslationSettings(cfg["translation"]); err == nil && tr.Enabled {
		hasTranslation = true
	}

	hasBudget := false
	if b := Object(cfg["budget"]); b != nil {
		if enabled, ok := b["enabled"].(bool); ok && enabled {
			hasBudget = true
		}
	}

	hasSubagents := false
	if sub := Object(cfg["subagents"]); sub != nil {
		if mode := String(sub["mode"]); mode != "" && mode != "inherit" {
			hasSubagents = true
		}
	}

	return BackupSummary{
		SchemaVersion:           payload.SchemaVersion,
		ExportedAt:              payload.ExportedAt,
		AppVersion:              payload.AppVersion,
		ConnectionCount:         len(Rows(cfg["connections"])),
		ModelCount:              len(Rows(cfg["models"])),
		CredentialCount:         credCount,
		IntegrationMode:         IntegrationMode(cfg),
		HasTranslation:          hasTranslation,
		HasBudget:               hasBudget,
		HasSubagents:            hasSubagents,
		ProxyEnabled:            proxy.Enabled,
		ProxyURLMasked:          MaskProxyURL(proxy.URL),
		ResilienceEnabled:       resilience.Enabled,
		SidebarMenuEnabled:      sidebar.Enabled,
		PromptPredictionEnabled: PromptPrediction(cfg),
	}
}
