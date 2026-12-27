package hotpatch

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testIndex = "<!doctype html><html><body>updated</body></html>"

type archiveEntry struct {
	name string
	body string
	kind byte
}

func testArchive(t *testing.T, entries ...archiveEntry) []byte {
	t.Helper()
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	tw := tar.NewWriter(gz)
	for _, entry := range entries {
		h := &tar.Header{Name: entry.name, Mode: 0600, Size: int64(len(entry.body)), Typeflag: entry.kind}
		if entry.kind == tar.TypeSymlink || entry.kind == tar.TypeLink {
			h.Linkname = "../outside"
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(entry.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func testKeys(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func testManifest(priv ed25519.PrivateKey, archive []byte, version string, components ...string) Manifest {
	sum := sha256.Sum256(archive)
	return Manifest{
		SchemaVersion: 1, BundleVersion: version, Channel: "stable", MinCoreVersion: "1.1.18",
		PublishedAt: "2026-11-29T00:00:00Z", Notes: "test patch", Components: components,
		Artifact: Artifact{URL: "patch.tar.gz", Filename: "patch.tar.gz", Size: int64(len(archive)),
			DigestAlgo: "sha256", Digest: base64.StdEncoding.EncodeToString(sum[:]), SignatureAlgo: "ed25519",
			Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, sum[:]))},
	}
}

func TestUpgradeRejectsUnboundedLegacyScripts(t *testing.T) {
	for _, component := range []string{"frontend", "injection", "providers", "compat"} {
		m := Manifest{MinCoreVersion: "1.1.24", Components: []string{component}}
		for _, ver := range []string{"1.2.0-preview.1", "1.2.0"} {
			if m.compatible(ver) != (component == "providers" || component == "compat") {
				t.Fatalf("unexpected %s compatibility on %s", component, ver)
			}
		}
		m.MinCoreVersion = "1.2.0-preview.1"
		if !m.compatible("1.2.0") {
			t.Fatalf("rejected current %s", component)
		}
	}
}

func TestApplyRestartUpgradeAndRollback(t *testing.T) {
	pub, priv := testKeys(t)
	const script = "__kwgTranslation;__kwgTranslate;__kwgTranslationReceive;__kwgTranslationConfig;__kwgTranslationGeneration;"
	const sidebar = "__kwgSidebarMenu;__kwgSidebarAction;__kwgSidebarReceive;__kwgSidebarGeneration;"
	first := testArchive(t,
		archiveEntry{"frontend/index.html", testIndex, tar.TypeReg},
		archiveEntry{"frontend/app.js", "oldBundle()", tar.TypeReg},
		archiveEntry{sidebarPath, sidebar, tar.TypeReg},
		archiveEntry{rendererPath, script, tar.TypeReg},
		archiveEntry{"providers/providers.json", `{"presets":[{}]}`, tar.TypeReg},
		archiveEntry{"providers/model-hints.json", `[]`, tar.TypeReg},
		archiveEntry{"compat/compat-rules.json", `{}`, tar.TypeReg},
	)
	second := testArchive(t, archiveEntry{"frontend/index.html", strings.ReplaceAll(testIndex, "updated", "second version"), tar.TypeReg})
	one := testManifest(priv, first, "2026.11.29.1", "providers", "injection", "frontend", "compat")
	two := testManifest(priv, second, "2026.11.29.2", "frontend")
	var selected atomic.Int32
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bundle, manifest := first, one
		if selected.Load() == 1 {
			bundle, manifest = second, two
		}
		switch r.URL.Path {
		case "/hotpatch-manifest.json":
			_ = json.NewEncoder(w).Encode(manifest)
		case "/patch.tar.gz":
			_, _ = w.Write(bundle)
		default:
			http.NotFound(w, r)
		}
	}))
	defer feed.Close()
	var callbacks [][]string
	opts := Options{StateDir: t.TempDir(), CurrentVersion: "1.1.18", FeedURL: feed.URL + "/hotpatch-manifest.json", PublicKey: pub,
		OnApplied: func(change []string) { callbacks = append(callbacks, change) }}
	mgr := newTestManager(t, opts)
	if st := mgr.Status(); st.State != "idle" || st.EmbeddedCoreVersion != "1.1.18" || st.CanRollback {
		t.Fatalf("initial status = %+v", st)
	}
	applyTestBundle(t, mgr, one.BundleVersion)
	for _, tc := range []struct {
		want string
		read func() ([]byte, bool)
	}{
		{testIndex, func() ([]byte, bool) { return mgr.ReadFrontend("index.html") }},
		{script, func() ([]byte, bool) { return mgr.ReadInjection("translation-renderer.v1.js") }},
		{sidebar, func() ([]byte, bool) { return mgr.ReadInjection("sidebar-menu.v1.js") }},
		{`{"presets":[{}]}`, mgr.ReadProviders}, {`[]`, mgr.ReadModelHints}, {`{}`, mgr.ReadCompatRules},
	} {
		data, ok := tc.read()
		if !ok || string(data) != tc.want {
			t.Fatalf("resource = %q, want %q", data, tc.want)
		}
		data[0] = 0
		if again, _ := tc.read(); string(again) != tc.want {
			t.Fatal("reader exposed mutable shared data")
		}
	}
	if st, err := mgr.Check(t.Context()); err != nil || st.State != "up_to_date" {
		t.Fatalf("unchanged check = %+v, %v", st, err)
	}
	selected.Store(1)
	applyTestBundle(t, mgr, two.BundleVersion)
	if _, ok := mgr.ReadFrontend("app.js"); ok {
		t.Fatal("file from previous bundle survived the switch")
	}
	mgr = newTestManager(t, opts)
	if st := mgr.Status(); st.CurrentBundleVersion != two.BundleVersion || !st.CanRollback {
		t.Fatalf("restored = %+v", st)
	}
	if st, err := mgr.Rollback(); err != nil || st.CurrentBundleVersion != one.BundleVersion || !st.FrontendChanged {
		t.Fatalf("rollback = %+v, %v", st, err)
	}
	if st, err := mgr.Rollback(); err != nil || st.CurrentBundleVersion != "" || st.CanRollback || !st.FrontendChanged {
		t.Fatalf("rollback to embedded = %+v, %v", st, err)
	}
	if len(callbacks) != 4 || !reflect.DeepEqual(callbacks[1], []string{"compat", "frontend", "injection", "providers"}) {
		t.Fatalf("callbacks = %v", callbacks)
	}
	applyTestBundle(t, mgr, two.BundleVersion)
	upgraded := opts
	upgraded.CurrentVersion = "1.1.19"
	if st := newTestManager(t, upgraded).Status(); st.CurrentBundleVersion != "" || st.State != "idle" || st.CanRollback {
		t.Fatalf("upgraded core restored stale overlay = %+v", st)
	}
}

func TestRestartRejectsDamagedIncompatibleAndMissingBundles(t *testing.T) {
	pub, priv := testKeys(t)
	archive := testArchive(t, archiveEntry{"frontend/index.html", testIndex, tar.TypeReg})
	manifest := testManifest(priv, archive, "2026.11.29.1", "frontend")
	manifest.MaxCoreVersion = "1.1.19"
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/patch.tar.gz" {
			_, _ = w.Write(archive)
			return
		}
		_ = json.NewEncoder(w).Encode(manifest)
	}))
	defer feed.Close()
	for _, name := range []string{"modified frontend", "missing directory", "incompatible core", "corrupt active record"} {
		t.Run(name, func(t *testing.T) {
			opts := Options{StateDir: t.TempDir(), CurrentVersion: "1.1.18", FeedURL: feed.URL + "/manifest.json", PublicKey: pub}
			mgr := newTestManager(t, opts)
			applyTestBundle(t, mgr, manifest.BundleVersion)
			home := filepath.Join(opts.StateDir, "hotpatch")
			version := filepath.Join(home, "versions", manifest.BundleVersion)
			var err error
			switch name {
			case "modified frontend":
				err = os.WriteFile(filepath.Join(version, "frontend", "index.html"), []byte("tampered"), 0600)
			case "missing directory":
				err = os.RemoveAll(version)
			case "incompatible core":
				opts.EmbeddedCoreVersion = opts.CurrentVersion
				opts.CurrentVersion = "1.1.20"
			case "corrupt active record":
				err = os.WriteFile(filepath.Join(home, activeFilename), []byte("{"), 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			mgr = newTestManager(t, opts)
			if st := mgr.Status(); st.CurrentBundleVersion != "" || st.CanRollback {
				t.Fatalf("restored invalid state = %+v", st)
			}
			if _, ok := mgr.ReadFrontend("index.html"); ok {
				t.Fatal("invalid resource exposed")
			}
		})
	}
}

func TestMirrorFallbackUsesChannelAndVerifiedArtifact(t *testing.T) {
	pub, priv := testKeys(t)
	archive := testArchive(t, archiveEntry{"frontend/index.html", testIndex, tar.TypeReg})
	manifest := testManifest(priv, archive, "2026.11.29.1", "frontend")
	manifest.Channel = "preview"
	for _, checkFails := range []bool{true, false} {
		t.Run(fmt.Sprintf("mirror_check_fails=%t", checkFails), func(t *testing.T) {
			var hits atomic.Int32
			server := func(prefix string, mirror bool) *httptest.Server {
				return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
					case prefix + "/hotpatch-manifest-preview.json":
						if mirror && checkFails {
							http.Error(w, "unavailable", 502)
							return
						}
						_ = json.NewEncoder(w).Encode(manifest)
					case prefix + "/patch.tar.gz":
						if mirror {
							corrupt := bytes.Clone(archive)
							corrupt[len(corrupt)-1] ^= 0xff
							_, _ = w.Write(corrupt)
							return
						}
						hits.Add(1)
						_, _ = w.Write(archive)
					default:
						http.NotFound(w, r)
					}
				}))
			}
			mirror := server("/org/repo/-/releases/latest/download", true)
			defer mirror.Close()
			github := server("/org/repo/releases/latest/download", false)
			defer github.Close()
			mgr := newTestManager(t, Options{StateDir: t.TempDir(), CurrentVersion: "1.1.18", Channel: "preview", MirrorBase: mirror.URL,
				GitHubWebBase: github.URL, GitHubRepo: "org/repo", PublicKey: pub})
			want := "cnb"
			if checkFails {
				want = "github"
			}
			st, err := mgr.Check(t.Context())
			if err != nil || st.Available == nil || st.Available.Source != want {
				t.Fatalf("check = %+v, %v", st, err)
			}
			st, err = mgr.Apply(t.Context())
			if err != nil || st.ActiveSource != "github" || hits.Load() != 1 {
				t.Fatalf("apply = %+v, %v; GitHub artifact hits=%d", st, err, hits.Load())
			}
		})
	}
}

func TestCheckAndApplyFailClosed(t *testing.T) {
	pub, priv := testKeys(t)
	_, wrongKey := testKeys(t)
	const version = "2026.11.29.1"
	archive := testArchive(t, archiveEntry{"frontend/index.html", testIndex, tar.TypeReg})
	badArchive := testArchive(t, archiveEntry{"frontend/../index.html", testIndex, tar.TypeReg})
	for _, tc := range []struct {
		name, current, code, stage string
		modify                     func(*Manifest)
		archive                    []byte
	}{
		{"unknown signature", "1.1.18", "hotpatch_check_failed", "check", func(m *Manifest) {
			m.Artifact.Signature = testManifest(wrongKey, archive, version, "frontend").Artifact.Signature
		}, archive},
		{"incompatible core", "1.1.18-preview.2", "hotpatch_core_version_incompatible", "check", nil, archive},
		{"archive digest mismatch", "1.1.18", "hotpatch_verification_failed", "apply", func(m *Manifest) {
			different := bytes.Clone(archive)
			different[0] ^= 0xff
			m.Artifact = testManifest(priv, different, version, "frontend").Artifact
		}, archive},
		{"signed unsafe archive", "1.1.18", "hotpatch_invalid_archive", "apply", nil, badArchive},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manifest := testManifest(priv, tc.archive, version, "frontend")
			if tc.modify != nil {
				tc.modify(&manifest)
			}
			feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/patch.tar.gz" {
					_, _ = w.Write(tc.archive)
					return
				}
				_ = json.NewEncoder(w).Encode(manifest)
			}))
			defer feed.Close()
			dir := t.TempDir()
			mgr := newTestManager(t, Options{StateDir: dir, CurrentVersion: tc.current, FeedURL: feed.URL + "/manifest.json", PublicKey: pub})
			st, err := mgr.Check(t.Context())
			if tc.stage == "apply" {
				if err != nil || st.State != "available" {
					t.Fatalf("check = %+v, %v", st, err)
				}
				st, err = mgr.Apply(t.Context())
			}
			if err == nil || st.State != "error" || st.LastError == nil || st.LastError.Code != tc.code || st.LastError.Stage != tc.stage {
				t.Fatalf("failure = %+v, %v", st, err)
			}
			if _, err := os.Stat(filepath.Join(dir, "hotpatch", activeFilename)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("failed verification wrote active state: %v", err)
			}
		})
	}
}

func TestArchiveExcludesUnsafeAndOversizedEntries(t *testing.T) {
	index := archiveEntry{"frontend/index.html", testIndex, tar.TypeReg}
	for _, entry := range []archiveEntry{
		{"/frontend/app.js", "", tar.TypeReg}, {"frontend/../app.js", "", tar.TypeReg},
		{"frontend/sub/app.js", "", tar.TypeReg}, {`frontend/A\app.js`, "", tar.TypeReg},
		{"frontend/NUL.js", "", tar.TypeReg}, {"frontend/link.js", "", tar.TypeSymlink},
		{"frontend/link.js", "", tar.TypeLink}, {"frontend/fifo.js", "", tar.TypeFifo},
		{"frontend/INDEX.html", "", tar.TypeReg}, {"frontend/big.js", strings.Repeat("x", maxFileSize+1), tar.TypeReg},
		{"compat/compat-rules.json", "{}", tar.TypeReg},
	} {
		if err := ValidateArchive(testArchive(t, index, entry), []string{"frontend"}); err == nil {
			t.Errorf("accepted archive entry %q (type %d)", entry.name, entry.kind)
		}
	}
	for _, tc := range []struct{ component, name, body string }{
		{"frontend", "frontend/index.html", "plain text"},
		{"frontend", "frontend/other.html", testIndex},
		{"providers", "providers/providers.json", `{"presets":[]}`},
		{"providers", "providers/model-hints.json", `null`},
		{"compat", "compat/compat-rules.json", `[]`},
		{"injection", rendererPath, "__kwgTranslationReceive;__kwgTranslationConfig;__kwgTranslationGeneration;__kwgTranslate;"},
		{"injection", sidebarPath, "__kwgSidebarMenu;__kwgSidebarAction;__kwgSidebarReceive;"},
		{"injection", predictionPath, "__kwgPrediction;__kwgPredictionAction;__kwgPredictionGeneration;status;deliver;"},
	} {
		if err := ValidateArchive(testArchive(t, archiveEntry{tc.name, tc.body, tar.TypeReg}), []string{tc.component}); err == nil {
			t.Errorf("accepted invalid %s", tc.name)
		}
	}
	large := strings.Repeat("a", maxFileSize)
	entries := []archiveEntry{index}
	for i := 0; i < 4; i++ {
		entries = append(entries, archiveEntry{fmt.Sprintf("frontend/large%d.js", i), large, tar.TypeReg})
	}
	if err := ValidateArchive(testArchive(t, entries...), []string{"frontend"}); err == nil {
		t.Fatal("accepted over 16 MiB of resources")
	}
	entries = []archiveEntry{index}
	for i := 0; i < maxFiles; i++ {
		entries = append(entries, archiveEntry{fmt.Sprintf("frontend/script%d.js", i), "", tar.TypeReg})
	}
	if err := ValidateArchive(testArchive(t, entries...), []string{"frontend"}); err == nil {
		t.Fatal("accepted more than 128 entries")
	}
	archive := testArchive(t, index)
	if err := ValidateArchive(append(bytes.Clone(archive), archive...), []string{"frontend"}); err == nil {
		t.Fatal("accepted concatenated gzip streams")
	}
}

func TestManifestLimitAndRedirectIsolation(t *testing.T) {
	pub, _ := testKeys(t)
	var hits atomic.Int32
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer destination.Close()
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, destination.URL, http.StatusFound)
			return
		}
		_, _ = w.Write(bytes.Repeat([]byte(" "), MaxManifestSize+1))
	}))
	defer feed.Close()
	for _, path := range []string{"/redirect", "/manifest"} {
		mgr := newTestManager(t, Options{StateDir: t.TempDir(), CurrentVersion: "development", FeedURL: feed.URL + path, PublicKey: pub})
		if st, err := mgr.Check(t.Context()); err == nil || st.State != "error" {
			t.Fatalf("check %s = %+v, %v", path, st, err)
		}
	}
	if hits.Load() != 0 {
		t.Fatal("redirect left the release origin")
	}
}

func TestManifestAndDownloadTimeouts(t *testing.T) {
	pub, priv := testKeys(t)
	archive := testArchive(t, archiveEntry{"frontend/index.html", testIndex, tar.TypeReg})
	manifest := testManifest(priv, archive, "2026.11.29.1", "frontend")
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/slow-manifest":
			<-r.Context().Done()
		case "/patch.tar.gz":
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		default:
			_ = json.NewEncoder(w).Encode(manifest)
		}
	}))
	defer feed.Close()
	opts := Options{StateDir: t.TempDir(), CurrentVersion: "development", PublicKey: pub,
		CheckSourceTimeout: 200 * time.Millisecond, DownloadStallTimeout: 100 * time.Millisecond, FeedURL: feed.URL + "/slow-manifest"}
	mgr := newTestManager(t, opts)
	if st, err := mgr.Check(t.Context()); err == nil || st.State != "error" {
		t.Fatalf("checked stalled manifest = %+v, %v", st, err)
	}
	opts.FeedURL = feed.URL + "/manifest.json"
	mgr = newTestManager(t, opts)
	if st, err := mgr.Check(t.Context()); err != nil || st.State != "available" {
		t.Fatalf("check = %+v, %v", st, err)
	}
	if st, err := mgr.Apply(t.Context()); err == nil || st.LastError == nil || st.LastError.Code != "hotpatch_download_failed" {
		t.Fatalf("applied stalled archive = %+v, %v", st, err)
	}
}

func newTestManager(t *testing.T, opts Options) *Manager {
	t.Helper()
	mgr, err := NewManager(opts)
	if err != nil {
		t.Fatal(err)
	}
	return mgr
}

func applyTestBundle(t *testing.T, mgr *Manager, version string) {
	t.Helper()
	st, err := mgr.Check(t.Context())
	if err != nil || st.State != "available" || st.Available.BundleVersion != version || st.LastCheckedAt == "" {
		t.Fatalf("check = %+v, %v", st, err)
	}
	st, err = mgr.Apply(t.Context())
	if err != nil || st.State != "applied" || st.CurrentBundleVersion != version || st.Available != nil || st.AppliedAt == "" {
		t.Fatalf("apply = %+v, %v", st, err)
	}
}

func TestHotpatchDoesNotLoadNewerCoreBundleAfterCoreRollback(t *testing.T) {
	pub, priv := testKeys(t)
	archive := testArchive(t, archiveEntry{"frontend/index.html", testIndex, tar.TypeReg})
	manifest := testManifest(priv, archive, "2026.12.11.1", "frontend")
	manifest.MinCoreVersion = "1.1.18"
	manifest.MaxCoreVersion = ""
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/patch.tar.gz" {
			_, _ = w.Write(archive)
			return
		}
		_ = json.NewEncoder(w).Encode(manifest)
	}))
	defer feed.Close()

	stateDir := t.TempDir()
	mgr20 := newTestManager(t, Options{
		StateDir: stateDir, CurrentVersion: "1.1.20", EmbeddedCoreVersion: "1.1.20",
		PublicKey: pub, FeedURL: feed.URL + "/manifest.json",
	})
	applyTestBundle(t, mgr20, "2026.12.11.1")

	// Rolling back the core binary to 1.1.19 must NOT load the bundle applied on 1.1.20.
	mgr19 := newTestManager(t, Options{
		StateDir: stateDir, CurrentVersion: "1.1.19", EmbeddedCoreVersion: "1.1.19",
		PublicKey: pub, FeedURL: feed.URL + "/manifest.json",
	})
	if st := mgr19.Status(); st.CurrentBundleVersion != "" || st.State != "idle" {
		t.Fatalf("rolled-back core loaded newer core hotpatch: %+v", st)
	}
}

func TestHotpatchChannelChangeDuringCheckDiscardsOldCandidate(t *testing.T) {
	pub, priv := testKeys(t)
	archive := testArchive(t, archiveEntry{"frontend/index.html", testIndex, tar.TypeReg})
	manifest := testManifest(priv, archive, "2026.12.11.2", "frontend")
	var preview atomic.Bool
	var manager atomic.Pointer[Manager]
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		preview.Store(true)
		manager.Load().OnChannelChanged()
		_ = json.NewEncoder(w).Encode(manifest)
	}))
	defer feed.Close()
	mgr := newTestManager(t, Options{StateDir: t.TempDir(), CurrentVersion: "1.1.20", PublicKey: pub,
		FeedURL: feed.URL + "/manifest.json", CurrentChannel: func() string {
			if preview.Load() {
				return "preview"
			}
			return "stable"
		}})
	manager.Store(mgr)
	st, err := mgr.Check(t.Context())
	if err != nil || !preview.Load() || st.State != "idle" || st.Available != nil || mgr.Status().Available != nil {
		t.Fatalf("superseded check returned state=%s, err=%v", st.State, err)
	}
}

func TestHotpatchOnChannelChangedClearsAvailableCandidate(t *testing.T) {
	pub, priv := testKeys(t)
	archive := testArchive(t, archiveEntry{"frontend/index.html", testIndex, tar.TypeReg})
	manifest := testManifest(priv, archive, "2026.12.11.2", "frontend")
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(manifest)
	}))
	defer feed.Close()

	mgr := newTestManager(t, Options{
		StateDir: t.TempDir(), CurrentVersion: "1.1.20", EmbeddedCoreVersion: "1.1.20",
		PublicKey: pub, FeedURL: feed.URL + "/manifest.json",
	})
	if st, err := mgr.Check(t.Context()); err != nil || st.State != "available" || st.Available == nil {
		t.Fatalf("check = %+v, %v", st, err)
	}
	mgr.OnChannelChanged()
	if st := mgr.Status(); st.State != "idle" || st.Available != nil {
		t.Fatalf("OnChannelChanged kept stale candidate: %+v", st)
	}
}
