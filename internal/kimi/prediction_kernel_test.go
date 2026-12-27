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
