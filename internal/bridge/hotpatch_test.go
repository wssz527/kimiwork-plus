package bridge

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wssz527/kimiwork-plus/internal/appupdate"
	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/hotpatch"
)

func TestHotpatchHTTPAPIAndFrontendLifecycle(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	store, err := core.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	const html = "<!doctype html><html><body>hotpatch test</body></html>"
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "frontend/index.html", Mode: 0600, Size: int64(len(html))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(html)); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(archive.Bytes())
	manifest := hotpatch.Manifest{
		SchemaVersion: 1, BundleVersion: "2026.11.29.1", MinCoreVersion: "1.1.18", Channel: "stable",
		PublishedAt: "2026-11-29T00:00:00Z", Components: []string{"frontend"},
		Artifact: hotpatch.Artifact{URL: "patch.tar.gz", Filename: "patch.tar.gz", Size: int64(archive.Len()),
			DigestAlgo: "sha256", Digest: base64.StdEncoding.EncodeToString(digest[:]),
			SignatureAlgo: "ed25519", Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, digest[:]))},
	}
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/patch.tar.gz" {
			_, _ = w.Write(archive.Bytes())
			return
		}
		_ = json.NewEncoder(w).Encode(manifest)
	}))
	defer feed.Close()
	patches, err := hotpatch.NewManager(hotpatch.Options{StateDir: dir, CurrentVersion: "1.1.18", FeedURL: feed.URL + "/manifest.json", PublicKey: pub})
	if err != nil {
		t.Fatal(err)
	}
	updates, err := appupdate.NewManager(appupdate.Options{StateDir: dir, CurrentVersion: "1.1.18", PublicKey: pub, DisableAutoRun: true})
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{Store: store, StateDir: dir, Hotpatch: patches, Updates: updates}
	if err := svc.Start("0"); err != nil {
		updates.Close()
		t.Fatal(err)
	}
	defer svc.Close(t.Context())

	request := func(method, path string, fill func(*http.Request), payload string) (*http.Response, []byte) {
		t.Helper()
		req, err := http.NewRequest(method, svc.Endpoint.URL+path, strings.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		if fill != nil {
			fill(req)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp, body
	}
	authorized := func(req *http.Request) {
		req.Header.Set("Authorization", "Bearer "+svc.Endpoint.Key)
		req.Header.Set("Origin", svc.Endpoint.URL)
		req.Header.Set("Content-Type", "application/json")
	}
	const route = "/api/updates/hotpatch"
	for _, tc := range []struct {
		method, path, body, change string
		code                       int
	}{
		{"GET", route, "", "Authorization", http.StatusUnauthorized},
		{"POST", route + "/check", "{}", "Origin", http.StatusForbidden},
		{"POST", route + "/apply", "{}", "Content-Type", http.StatusBadRequest},
		{"POST", route + "/rollback", "[]", "", http.StatusBadRequest},
	} {
		resp, body := request(tc.method, tc.path, func(req *http.Request) {
			authorized(req)
			if tc.change != "" {
				req.Header.Del(tc.change)
			}
		}, tc.body)
		if resp.StatusCode != tc.code {
			t.Fatalf("%s without %s: %d %s", tc.path, tc.change, resp.StatusCode, body)
		}
	}

	initial, embedded := request("GET", "/", nil, "")
	initialTag := initial.Header.Get("ETag")
	if initialTag == "" {
		t.Fatal("embedded HTML has no ETag")
	}
	conditional := func(tag string) func(*http.Request) {
		return func(req *http.Request) { req.Header.Set("If-None-Match", `"other", W/`+tag) }
	}
	if res, body := request("GET", "/", conditional(initialTag), ""); res.StatusCode != 304 || len(body) != 0 || res.Header.Get("Content-Security-Policy") == "" || res.Header.Get("Cache-Control") != "no-cache" {
		t.Fatalf("embedded validation: %d %v %q", res.StatusCode, res.Header, body)
	}
	var overlayTag string
	_, embeddedScript := request("GET", "/app.js", nil, "")
	for _, tc := range []struct {
		method, path, state string
		reload              bool
	}{
		{"GET", route, "idle", false},
		{"POST", route + "/check", "available", false},
		{"POST", route + "/apply", "applied", true},
		{"GET", "/api/state", "applied", false},
		{"POST", route + "/rollback", "idle", true},
	} {
		resp, body := request(tc.method, tc.path, authorized, "{}")
		var doc core.Document
		if err := json.Unmarshal(body, &doc); err != nil || resp.StatusCode != http.StatusOK || core.Object(doc["hotpatch"])["state"] != tc.state {
			t.Fatalf("%s %s: %d %s (%v)", tc.method, tc.path, resp.StatusCode, body, err)
		}
		if tc.method == "POST" && doc["ok"] != true {
			t.Fatalf("%s failed: %s", tc.path, body)
		}
		if reload, _ := doc["reloadUI"].(bool); reload != tc.reload {
			t.Fatalf("%s reloadUI = %v", tc.path, doc["reloadUI"])
		}
		if tc.path == "/api/state" && core.Object(doc["updates"])["state"] != "idle" {
			t.Fatalf("full update state changed: %s", body)
		}
		if tc.state == "applied" {
			if resp, body = request("GET", "/", conditional(initialTag), ""); resp.StatusCode != 200 || string(body) != html || resp.Header.Get("Cache-Control") != "no-cache" {
				t.Fatalf("overlay = %d %s %q", resp.StatusCode, resp.Header.Get("Cache-Control"), body)
			}
			overlayTag = resp.Header.Get("ETag")
			if overlayTag == "" || overlayTag == initialTag {
				t.Fatalf("overlay ETag did not change: %s", overlayTag)
			}
			if res, body := request("GET", "/", conditional(overlayTag), ""); res.StatusCode != 304 || len(body) != 0 {
				t.Fatalf("overlay validation: %d %q", res.StatusCode, body)
			}
			if resp, body = request("HEAD", "/index.html", nil, ""); resp.StatusCode != 200 || len(body) != 0 || resp.Header.Get("Cache-Control") != "no-cache" {
				t.Fatalf("overlay HEAD = %d %s %q", resp.StatusCode, resp.Header.Get("Cache-Control"), body)
			}
			if _, body = request("GET", "/app.js", nil, ""); !bytes.Equal(body, embeddedScript) || len(body) == 0 {
				t.Fatal("miss did not fall back to embedded JavaScript")
			}
		}
	}
	if res, restored := request("GET", "/", conditional(overlayTag), ""); res.StatusCode != 200 || res.Header.Get("ETag") != initialTag || !bytes.Equal(restored, embedded) || len(restored) == 0 {
		t.Fatal("rollback did not restore embedded HTML")
	}
}
