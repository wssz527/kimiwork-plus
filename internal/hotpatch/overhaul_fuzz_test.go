package hotpatch

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"path"
	"strings"
	"testing"
)

func FuzzDecodeArchive(f *testing.F) {
	var fixtures [][]byte
	for _, name := range []string{"frontend/index.html", "../index.html", "/frontend/index.html"} {
		var archive bytes.Buffer
		gzipWriter := gzip.NewWriter(&archive)
		tarWriter := tar.NewWriter(gzipWriter)
		body := []byte("<html>fixture</html>")
		if err := tarWriter.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o600, Size: int64(len(body))}); err != nil {
			f.Fatal(err)
		}
		if _, err := tarWriter.Write(body); err != nil {
			f.Fatal(err)
		}
		if err := tarWriter.Close(); err != nil {
			f.Fatal(err)
		}
		if err := gzipWriter.Close(); err != nil {
			f.Fatal(err)
		}
		fixtures = append(fixtures, archive.Bytes())
		f.Add(archive.Bytes())
	}
	for _, invalid := range fixtures[1:] {
		if _, err := decodeArchive(invalid, []string{"frontend"}); err == nil {
			f.Fatal("archive accepted an unsafe entry")
		}
	}
	f.Fuzz(func(t *testing.T, compressed []byte) {
		files, err := decodeArchive(compressed, []string{"frontend"})
		if err != nil {
			return
		}
		if len(files) == 0 || len(files) > maxFiles || len(files["frontend/index.html"]) == 0 {
			t.Fatal("archive accepted without its required index or within its entry limit")
		}
		var expanded int64
		for name, data := range files {
			if path.Clean(name) != name || path.IsAbs(name) || !strings.HasPrefix(name, "frontend/") || len(data) > maxFileSize {
				t.Fatalf("accepted unsafe resource %q", name)
			}
			expanded += int64(len(data))
		}
		if expanded > maxExpandedSize {
			t.Fatalf("expanded archive exceeds limit: %d", expanded)
		}
	})
}
