package bridge

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/wssz527/kimiwork-plus/assets/injection"
	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/hotpatch"
	"github.com/wssz527/kimiwork-plus/internal/kimi"
)

func buildSignedHotpatchArchive(t *testing.T, priv ed25519.PrivateKey, version string, files map[string]string, components []string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		hdr := &tar.Header{
			Name:     name,
			Mode:     0o644,
			Size:     int64(len(body)),
			Typeflag: tar.TypeReg,
			Format:   tar.FormatUSTAR,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	archive := buf.Bytes()
	sum := sha256.Sum256(archive)
	sig := ed25519.Sign(priv, sum[:])

	manifest := map[string]any{
		"schemaVersion":  1,
		"bundleVersion":  version,
		"channel":        "stable",
		"minCoreVersion": "1.0.0",
		"notes":          "wiring test",
		"publishedAt":    "2026-11-29T00:00:00Z",
		"components":     components,
		"artifact": map[string]any{
			"url":           "bundle.tar.gz",
			"filename":      "bundle.tar.gz",
			"size":          len(archive),
			"digestAlgo":    "sha256",
			"digest":        base64.StdEncoding.EncodeToString(sum[:]),
			"signatureAlgo": "ed25519",
			"signature":     base64.StdEncoding.EncodeToString(sig),
		},
	}
	rawManifest, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	return archive, string(rawManifest)
}

func TestHotpatchWiringSyncsProvidersCompatAndRecoveryHook(t *testing.T) {
	t.Cleanup(func() { SyncHotpatchOverrides(nil) })

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, embedded, err := injection.PredictionRenderer()
	if err != nil {
		t.Fatal(err)
	}
	const prediction = "__kwgPrediction;__kwgPredictionAction;__kwgPredictionGeneration;status;deliver;retirePrevious;"
	providersPayload := `{"presets":[{"id":"hotpatch-demo","name":"Hotpatch Demo","kind":"api","region":"global","baseURL":"https://demo.example.com/v1","protocols":["chat"],"models":[{"id":"demo-1","name":"Demo 1","protocols":["chat"],"contextWindow":131072,"tools":true,"reasoning":false,"inputModalities":["text"]}]}]}`
	hintsPayload := `[{"id":"demo-1","patterns":["demo-1"],"name":"Demo 1","contextWindow":262144,"tools":true,"reasoning":true,"inputModalities":["text"]}]`
	compatPayload := `{"extraAgentApiSymbols":["kimiAgentAPIv2"],"rulesVersion":"2026.11.29.1"}`

	archive, manifest := buildSignedHotpatchArchive(t, priv, "2026.11.29.1", map[string]string{
		"providers/providers.json":          providersPayload,
		"providers/model-hints.json":        hintsPayload,
		"compat/compat-rules.json":          compatPayload,
		"injection/prompt-prediction.v1.js": prediction,
	}, []string{"providers", "compat", "injection"})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/hotpatch-manifest.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(manifest))
		case "/bundle.tar.gz":
			w.Header().Set("Content-Type", "application/gzip")
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var mgr *hotpatch.Manager
	mgr, err = hotpatch.NewManager(hotpatch.Options{
		StateDir:       t.TempDir(),
		CurrentVersion: "1.1.18",
		FeedURL:        srv.URL + "/hotpatch-manifest.json",
		PublicKey:      pub,
		HTTPClient:     srv.Client(),
		OnApplied: func(_ []string) {
			SyncHotpatchOverrides(mgr)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	SyncHotpatchOverrides(mgr)
	if core.Preset("hotpatch-demo") != nil {
		t.Fatalf("unexpected hotpatch preset before recovery hook")
	}

	hook := HotpatchRecoveryCheckHook(mgr)
	if !hook(context.Background()) {
		t.Fatalf("expected recovery hook to apply available hotpatch")
	}
	if p := core.Preset("hotpatch-demo"); p == nil || core.String(p["name"]) != "Hotpatch Demo" {
		t.Fatalf("expected hotpatch provider preset active, got %#v", p)
	}
	if data, _, err := injection.PredictionRenderer(); err != nil || string(data) != prediction {
		t.Fatalf("prediction override not active: %v", err)
	}
	if hook(context.Background()) {
		t.Fatalf("expected second recovery hook call to report no newer hotpatch")
	}

	if _, err := mgr.Rollback(); err != nil {
		t.Fatalf("rollback failed: %v", err)
	}
	if core.Preset("hotpatch-demo") != nil {
		t.Fatalf("expected hotpatch preset cleared after rollback")
	}
	if _, restored, err := injection.PredictionRenderer(); err != nil || restored != embedded {
		t.Fatalf("prediction override survived rollback: %+v, %v", restored, err)
	}
	if core.Preset("opencode-go") == nil {
		t.Fatalf("expected embedded opencode-go preset restored after rollback")
	}
	_ = kimi.CompatRulesOverride{}
}

func TestInvalidHotpatchOverridesReturnErrorAndRollBack(t *testing.T) {
	for _, tc := range []struct {
		name, path, component, payload string
		want                           error
	}{
		{"model hints", "providers/model-hints.json", "providers", `[1]`, errHotpatchModelHints},
		{"compat rules", "compat/compat-rules.json", "compat", `{"extraAgentApiSymbols":12}`, errHotpatchCompatRules},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(func() { _ = SyncHotpatchOverrides(nil) })
			pub, priv, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			files := map[string]string{tc.path: tc.payload}
			if tc.component == "providers" {
				files["providers/providers.json"] = `{"presets":[{}]}`
			}
			archive, manifest := buildSignedHotpatchArchive(t, priv, "2026.11.29.1", files, []string{tc.component})
			feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/bundle.tar.gz" {
					_, _ = w.Write(archive)
					return
				}
				_, _ = w.Write([]byte(manifest))
			}))
			defer feed.Close()
			manager, err := hotpatch.NewManager(hotpatch.Options{StateDir: t.TempDir(), CurrentVersion: "1.1.18", FeedURL: feed.URL + "/manifest.json", HTTPClient: feed.Client(), PublicKey: pub})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := manager.Check(t.Context()); err != nil {
				t.Fatal(err)
			}
			if _, err := applyHotpatch(t.Context(), manager); !errors.Is(err, tc.want) {
				t.Fatalf("apply returned %v, want %v", err, tc.want)
			}
			if current := manager.Status().CurrentBundleVersion; current != "" {
				t.Fatalf("invalid bundle %s remained active", current)
			}
		})
	}
}

func TestApplyHotpatchFailedRollbackDoesNotBroadcastReloadUI(t *testing.T) {
	t.Cleanup(func() { _ = SyncHotpatchOverrides(nil) })
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"frontend/index.html":      "<html><body>bad</body></html>",
		"compat/compat-rules.json": `{"extraAgentApiSymbols":12}`,
	}
	archive, manifest := buildSignedHotpatchArchive(t, priv, "2026.12.8.1", files, []string{"frontend", "compat"})
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bundle.tar.gz" {
			_, _ = w.Write(archive)
			return
		}
		_, _ = w.Write([]byte(manifest))
	}))
	defer feed.Close()

	store, err := core.Open(t.TempDir() + "/state")
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{Store: store}
	t.Cleanup(func() { _ = svc.Close(context.Background()) })

	manager, err := hotpatch.NewManager(hotpatch.Options{
		StateDir:       t.TempDir(),
		CurrentVersion: "1.1.18",
		FeedURL:        feed.URL + "/manifest.json",
		HTTPClient:     feed.Client(),
		PublicKey:      pub,
		OnApplied:      svc.HotpatchApplied,
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.Hotpatch = manager

	ch, _, ok := svc.events.subscribe(svc)
	if !ok {
		t.Fatal("failed to subscribe to events")
	}
	defer svc.events.unsubscribe(ch)

	if _, err := manager.Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := applyHotpatch(t.Context(), manager); !errors.Is(err, errHotpatchCompatRules) {
		t.Fatalf("apply returned %v, want %v", err, errHotpatchCompatRules)
	}
	if got := manager.Status().CurrentBundleVersion; got != "" {
		t.Fatalf("expected rollback to built-in default, got %q", got)
	}
	select {
	case ev := <-ch:
		if ev.ReloadUI != nil && *ev.ReloadUI {
			t.Fatalf("failed hotpatch rollback spuriously broadcast reloadUI=true: %+v", ev)
		}
	case <-time.After(250 * time.Millisecond):
	}
}
