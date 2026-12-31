package kimi

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestExtractPredictionKernelSafeAndCached(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "daimon-core.tar.gz")
	body := []byte("export const fixture = 1;\n")
	sum := sha256.Sum256(body)
	wantSHA := hex.EncodeToString(sum[:])
	writeFixtureTar := func(entries map[string]string, extraName string) {
		f, err := os.Create(archive)
		if err != nil {
			t.Fatal(err)
		}
		gz := gzip.NewWriter(f)
		tw := tar.NewWriter(gz)
		for name, content := range entries {
			if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(content)), Typeflag: tar.TypeReg}); err != nil {
				t.Fatal(err)
			}
			if _, err := tw.Write([]byte(content)); err != nil {
				t.Fatal(err)
			}
		}
		if extraName != "" {
			_ = tw.WriteHeader(&tar.Header{Name: extraName, Mode: 0o600, Size: 1, Typeflag: tar.TypeReg})
			_, _ = tw.Write([]byte("x"))
		}
		_ = tw.Close()
		_ = gz.Close()
		_ = f.Close()
	}
	writeFixtureTar(map[string]string{"./" + predictionKernelRel: string(body), "./bundle.json": `{"version":"test"}`}, "")

	state := filepath.Join(dir, "state")
	p1, err := extractPredictionKernel(state, archive, wantSHA)
	if err != nil || sha256FileHex(p1) != wantSHA {
		t.Fatalf("extract failed: %s %v", p1, err)
	}
	p2, err := extractPredictionKernel(state, archive, wantSHA)
	if err != nil || p1 != p2 {
		t.Fatalf("cache miss on second call: %s %v", p2, err)
	}

	if _, err := extractPredictionKernel(filepath.Join(dir, "bad-hash"), archive, sha256Hex("other")); err == nil {
		t.Fatal("hash mismatch accepted")
	}
	writeFixtureTar(map[string]string{predictionKernelRel: string(body)}, "../escape.txt")
	if _, err := extractPredictionKernel(filepath.Join(dir, "bad-path"), archive, wantSHA); err == nil {
		t.Fatal("path traversal entry accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, "escape.txt")); err == nil {
		t.Fatal("traversal file written outside destination")
	}
}

func TestPredictionKernelBundleExtractsSiblingModulesAndRejectsTraversal(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "daimon-core.tar.gz")
	kernel := []byte("import './chunk-helper.mjs';\nexport const ok = true;\n")
	helper := []byte("export const helper = 1;\n")
	ksum := sha256.Sum256(kernel)
	wantDigest := hex.EncodeToString(ksum[:])

	writeTar := func(extraTraverse bool) {
		f, err := os.Create(archive)
		if err != nil {
			t.Fatal(err)
		}
		gz := gzip.NewWriter(f)
		tw := tar.NewWriter(gz)
		entries := []struct {
			hdr  *tar.Header
			body []byte
		}{
			{hdr: &tar.Header{Name: "./", Typeflag: tar.TypeDir, Mode: 0o700}, body: nil},
			{hdr: &tar.Header{Name: "./app/", Typeflag: tar.TypeDir, Mode: 0o700}, body: nil},
			{hdr: &tar.Header{Name: "./" + predictionKernelRel, Typeflag: tar.TypeReg, Mode: 0o600, Size: int64(len(kernel))}, body: kernel},
			{hdr: &tar.Header{Name: "app/daimon/dist/kimi-code-v2/chunk-helper.mjs", Typeflag: tar.TypeReg, Mode: 0o600, Size: int64(len(helper))}, body: helper},
			// Unrelated symlink in node_modules must be skipped safely, never materialized or fail extraction.
			{hdr: &tar.Header{Name: "app/daimon/node_modules/.bin/tool", Typeflag: tar.TypeSymlink, Linkname: "../tool/bin.js", Mode: 0o777}, body: nil},
		}
		if extraTraverse {
			entries = append(entries, struct {
				hdr  *tar.Header
				body []byte
			}{hdr: &tar.Header{Name: "../evil.txt", Typeflag: tar.TypeReg, Mode: 0o600, Size: 4}, body: []byte("evil")})
		}
		for _, e := range entries {
			if err := tw.WriteHeader(e.hdr); err != nil {
				t.Fatal(err)
			}
			if len(e.body) > 0 {
				if _, err := tw.Write(e.body); err != nil {
					t.Fatal(err)
				}
			}
		}
		_ = tw.Close()
		_ = gz.Close()
		_ = f.Close()
	}
	writeTar(false)
	outDir := filepath.Join(dir, "out")
	gotDigest, err := extractPredictionKernelBundle(archive, outDir)
	if err != nil || gotDigest != wantDigest {
		t.Fatalf("bundle extraction failed: err=%v digest=%s want=%s", err, gotDigest, wantDigest)
	}
	helperPath := filepath.Join(outDir, "app", "daimon", "dist", "kimi-code-v2", "chunk-helper.mjs")
	if data, err := os.ReadFile(helperPath); err != nil || string(data) != string(helper) {
		t.Fatalf("sibling module was not extracted alongside kernel: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(outDir, "app", "daimon", "node_modules", ".bin", "tool")); !os.IsNotExist(err) {
		t.Fatalf("symlink must never be materialized on disk: err=%v", err)
	}

	writeTar(true)
	if _, err := extractPredictionKernelBundle(archive, filepath.Join(dir, "bad-out")); err == nil {
		t.Fatal("traversal entry must reject the archive")
	}
	if _, err := os.Stat(filepath.Join(dir, "evil.txt")); !os.IsNotExist(err) {
		t.Fatal("traversal file written outside destination")
	}
}
