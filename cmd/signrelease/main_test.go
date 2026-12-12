package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wssz527/kimiwork-plus/internal/hotpatch"
)

func TestGenerateKeypairPreservesExistingFiles(t *testing.T) {
	for _, name := range []string{"ed25519.key", "ed25519.pub"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, name)
			writeFixture(t, path, []byte("preserve"))
			if err := generateKeypair(dir); err == nil {
				t.Fatal("existing file overwritten")
			}
			if !bytes.Equal(readFixture(t, path), []byte("preserve")) {
				t.Fatal("existing file modified")
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
				t.Fatal("partial pair left behind")
			}
		})
	}
}

func TestReleaseModeSignsEachArchitecture(t *testing.T) {
	dir := t.TempDir()
	pub, key := testSigningKey(t, dir)
	out := filepath.Join(dir, "update-manifest.json")
	args := []string{"-key", key, "-version", "v1.1.18", "-base-url", "https://example.test/releases/", "-out", out}
	want := []struct{ platform, arch, filename string }{
		{"darwin", "arm64", "macos-arm64.zip"}, {"darwin", "amd64", "macos-amd64.zip"},
		{"darwin", "", "macos-universal.zip"}, {"windows", "amd64", "windows-amd64.zip"},
	}
	for _, spec := range want {
		file := filepath.Join(dir, spec.filename)
		writeFixture(t, file, []byte(spec.filename))
		args = append(args, "-artifact", spec.platform+":"+spec.arch+":"+file)
	}
	if err := run(args); err != nil {
		t.Fatal(err)
	}
	var release manifest
	if err := json.Unmarshal(readFixture(t, out), &release); err != nil {
		t.Fatal(err)
	}
	if release.Version != "1.1.18" || release.Channel != "stable" || len(release.Artifacts) != len(want) {
		t.Fatalf("release = %+v", release)
	}
	for i, artifact := range release.Artifacts {
		spec := want[i]
		if artifact.Platform != spec.platform || artifact.Arch != spec.arch || artifact.Filename != spec.filename ||
			artifact.URL != "https://example.test/releases/"+spec.filename {
			t.Fatalf("artifact = %+v, want %+v", artifact, spec)
		}
		assertProof(t, pub, dir, artifact.Filename, artifact.Digest, artifact.Signature)
	}
}

func TestHotpatchModeSignsArchiveAcceptedByRuntime(t *testing.T) {
	dir := t.TempDir()
	pub, key := testSigningKey(t, dir)
	notes := filepath.Join(dir, "notes.txt")
	writeFixture(t, notes, []byte(" Signed frontend update.\n"))
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	writer := tar.NewWriter(gz)
	const index = "<!doctype html><html><body>patched</body></html>"
	if err := writer.WriteHeader(&tar.Header{Name: "frontend/index.html", Mode: 0600, Size: int64(len(index))}); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write([]byte(index)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	const filename = "KimiWorkPlus-hotpatch-2026.11.29.1.tar.gz"
	bundle := filepath.Join(dir, filename)
	out := filepath.Join(dir, "hotpatch-manifest-preview.json")
	writeFixture(t, bundle, archive.Bytes())
	feed := httptest.NewServer(http.FileServer(http.Dir(dir)))
	defer feed.Close()
	if err := run([]string{"-mode", "hotpatch", "-key", key, "-bundle-version", "2026.11.29.1",
		"-min-core", "1.1.18", "-max-core", "1.1.19", "-channel", "preview", "-components", "frontend",
		"-notes-file", notes, "-tarball", bundle, "-base-url", feed.URL + "/", "-out", out}); err != nil {
		t.Fatal(err)
	}
	var manifest hotpatch.Manifest
	if err := json.Unmarshal(readFixture(t, out), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Notes != "Signed frontend update." || manifest.MaxCoreVersion != "1.1.19" || manifest.Artifact.URL != feed.URL+"/"+filename {
		t.Fatalf("manifest = %+v", manifest)
	}
	assertProof(t, pub, dir, filename, manifest.Artifact.Digest, manifest.Artifact.Signature)
	mgr, err := hotpatch.NewManager(hotpatch.Options{StateDir: t.TempDir(), CurrentVersion: "1.1.18", Channel: "preview", FeedURL: feed.URL + "/" + filepath.Base(out), PublicKey: pub})
	if err != nil {
		t.Fatal(err)
	}
	if st, err := mgr.Check(t.Context()); err != nil || st.State != "available" {
		t.Fatalf("check = %+v, %v", st, err)
	}
	if st, err := mgr.Apply(t.Context()); err != nil || st.State != "applied" {
		t.Fatalf("apply = %+v, %v", st, err)
	}
	if data, ok := mgr.ReadFrontend("index.html"); !ok || string(data) != index {
		t.Fatalf("read = %q, %t", data, ok)
	}
}

func testSigningKey(t *testing.T, dir string) (ed25519.PublicKey, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(dir, "signing.key")
	writeFixture(t, key, []byte(hex.EncodeToString(priv)))
	return pub, key
}

func assertProof(t *testing.T, pub ed25519.PublicKey, dir, filename, digest, signature string) {
	t.Helper()
	sum := sha256.Sum256(readFixture(t, filepath.Join(dir, filename)))
	sig, err := base64.StdEncoding.DecodeString(signature)
	if err != nil || digest != base64.StdEncoding.EncodeToString(sum[:]) || !ed25519.Verify(pub, sum[:], sig) {
		t.Fatalf("invalid signature or digest for %s", filename)
	}
	if strings.TrimSpace(string(readFixture(t, filepath.Join(dir, filename+".sig")))) != signature {
		t.Fatalf("signature sidecar differs for %s", filename)
	}
}

func readFixture(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func writeFixture(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}
