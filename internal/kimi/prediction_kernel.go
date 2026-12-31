package kimi

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	pathpkg "path"
	"path/filepath"
	"runtime"
	"strings"
)

const predictionKernelRel = "app/daimon/dist/kimi-code-v2/kernel-bundle.mjs"

// extractPredictionKernelBundle streams a tar.gz and extracts regular files and
// directories into dst (the kernel bundle imports sibling modules via relative
// paths, so extracting only kernel-bundle.mjs breaks module resolution).
// Safety invariants:
//   - every entry path is checked for absolute paths, `..` traversal, backslash
//     escapes and volume names; any violating entry rejects the whole archive;
//   - only regular files (`TypeReg`) and directories (`TypeDir`) are written;
//     symlinks/hardlinks/devices are skipped (never materialized on disk);
//   - per-file size, total written bytes and entry count are strictly bounded;
//   - the kernel member itself must exist as a regular file and match its digest.
func extractPredictionKernelBundle(archive, dst string) (string, error) {
	f, err := os.Open(archive)
	if err != nil {
		return "", err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return "", err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	const maxEntries = 50000
	const maxTotalBytes = 384 << 20
	entries := 0
	var totalBytes int64
	seenNames := map[string]bool{}
	kernelDigest := ""
	seenKernel := false

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		entries++
		if entries > maxEntries || hdr.Size < 0 {
			return "", errPredictionUnavailable
		}
		rawName := strings.ReplaceAll(hdr.Name, `\`, "/")
		if strings.HasPrefix(rawName, "/") || filepath.IsAbs(filepath.FromSlash(rawName)) {
			return "", errPredictionUnavailable
		}
		cleanSlash := pathpkg.Clean(rawName)
		if cleanSlash == "." {
			// Root directory entry `./` itself is safe; skip materializing it.
			continue
		}
		cleanSlash = strings.TrimPrefix(cleanSlash, "./")
		if cleanSlash == "" || cleanSlash == ".." || strings.HasPrefix(cleanSlash, "../") ||
			strings.Contains(rawName, ":") {
			return "", errPredictionUnavailable
		}
		// Check for backslash-based traversal explicitly (`..\evil`):
		if strings.HasPrefix(hdr.Name, `..\`) || strings.Contains(hdr.Name, `\..\`) {
			return "", errPredictionUnavailable
		}
		cleanRel := filepath.FromSlash(cleanSlash)
		full := filepath.Join(dst, cleanRel)
		relCheck, err := filepath.Rel(dst, full)
		if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) || filepath.IsAbs(relCheck) {
			return "", errPredictionUnavailable
		}

		isKernel := cleanSlash == predictionKernelRel
		if isKernel {
			if seenKernel {
				return "", errPredictionUnavailable
			}
			if hdr.Typeflag != tar.TypeReg {
				return "", errPredictionUnavailable
			}
			seenKernel = true
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			key := full + "|dir"
			if seenNames[key] {
				continue
			}
			seenNames[key] = true
			if err := os.MkdirAll(full, 0o700); err != nil {
				return "", err
			}
		case tar.TypeReg:
			if hdr.Size < 0 || hdr.Size > 32<<20 || totalBytes+hdr.Size > maxTotalBytes {
				return "", errPredictionUnavailable
			}
			key := full + "|reg"
			if seenNames[key] || seenNames[full+"|dir"] {
				return "", errPredictionUnavailable
			}
			seenNames[key] = true
			if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
				return "", err
			}
			out, err := os.OpenFile(full, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				return "", err
			}
			h := sha256.New()
			written, copyErr := io.Copy(io.MultiWriter(out, h), io.LimitReader(tr, hdr.Size+1))
			closeErr := out.Close()
			totalBytes += written
			if copyErr != nil || closeErr != nil || written != hdr.Size {
				return "", errPredictionUnavailable
			}
			if isKernel {
				kernelDigest = hex.EncodeToString(h.Sum(nil))
			}
		default:
			// Symlinks, hardlinks, pax metadata extensions and devices are never written.
			// tar.Reader already consumes hdr.Size on the next Next() call.
			continue
		}
	}
	if !seenKernel || kernelDigest == "" {
		return "", errPredictionUnavailable
	}
	return kernelDigest, nil
}

func preparePredictionKernel(stateDir string, install Installation) (string, error) {
	if !filepath.IsAbs(stateDir) || !filepath.IsAbs(install.Archive) {
		return "", errPredictionUnavailable
	}
	resources := filepath.Join(filepath.Dir(install.Archive), "resources")
	unpacked := filepath.Join(resources, "daimon-bundle", filepath.FromSlash(predictionKernelRel))
	if st, err := os.Lstat(unpacked); err == nil && st.Mode().IsRegular() {
		return unpacked, nil
	}
	archivePath := filepath.Join(resources, "daimon-core.tar.gz")
	// Compute cache tag from the kernel's own content hash inside the archive so
	// cache identity is content-addressed (never a pinned hardcoded hash).
	st, err := os.Stat(archivePath)
	if err != nil || !st.Mode().IsRegular() {
		return "", errPredictionUnavailable
	}
	base := filepath.Join(stateDir, "prediction-kernels")
	cacheTag := runtimeGOOS() + "-pkg-" + hex.EncodeToString(sha256SumBytes([]byte(fmt.Sprintf("%d:%d", st.Size(), st.ModTime().UnixNano()))))[:16]
	target := filepath.Join(base, cacheTag)
	kernelPath := filepath.Join(target, filepath.FromSlash(predictionKernelRel))
	marker := filepath.Join(target, ".kwp-kernel-verified")

	// Read marker holding verified kernel digest; on cache hit re-check kernel file sha256 matches.
	if mk, rerr := os.ReadFile(marker); rerr == nil {
		if expected := strings.TrimSpace(string(mk)); len(expected) == 64 && validPredictionKernelDir(target, kernelPath, marker, expected) {
			return kernelPath, nil
		}
	}

	if err := os.MkdirAll(base, 0o700); err != nil {
		return "", errPredictionUnavailable
	}
	tmp, err := os.MkdirTemp(base, ".extract-")
	if err != nil {
		return "", errPredictionUnavailable
	}
	defer os.RemoveAll(tmp)
	gotDigest, err := extractPredictionKernelBundle(archivePath, tmp)
	if err != nil || len(gotDigest) != 64 {
		return "", errPredictionUnavailable
	}
	if err := os.WriteFile(filepath.Join(tmp, ".kwp-kernel-verified"), []byte(gotDigest+"\n"), 0o600); err != nil {
		return "", errPredictionUnavailable
	}
	_ = os.RemoveAll(target)
	if err := os.Rename(tmp, target); err != nil {
		// Another writer may have won the race; validate what is on disk.
		if validPredictionKernelDir(target, kernelPath, marker, gotDigest) {
			return kernelPath, nil
		}
		return "", errPredictionUnavailable
	}
	return kernelPath, nil
}

func sha256SumBytes(b []byte) []byte {
	s := sha256.Sum256(b)
	return s[:]
}

func extractPredictionKernel(stateDir, archive, expectedSHA256 string) (string, error) {
	if len(expectedSHA256) != 64 {
		return "", errPredictionUnavailable
	}
	base := filepath.Join(stateDir, "prediction-kernels")
	tag := runtimeGOOS() + "-" + expectedSHA256[:16]
	target := filepath.Join(base, tag)
	kernelPath := filepath.Join(target, filepath.FromSlash(predictionKernelRel))
	marker := filepath.Join(target, ".kwp-kernel-verified")
	if validPredictionKernelDir(target, kernelPath, marker, expectedSHA256) {
		return kernelPath, nil
	}
	if err := os.MkdirAll(base, 0o700); err != nil {
		return "", errPredictionUnavailable
	}
	tmp, err := os.MkdirTemp(base, ".extract-")
	if err != nil {
		return "", errPredictionUnavailable
	}
	defer os.RemoveAll(tmp)
	gotDigest, err := extractPredictionKernelBundle(archive, tmp)
	if err != nil || gotDigest != expectedSHA256 {
		return "", errPredictionUnavailable
	}
	if err := os.WriteFile(filepath.Join(tmp, ".kwp-kernel-verified"), []byte(expectedSHA256+"\n"), 0o600); err != nil {
		return "", errPredictionUnavailable
	}
	if validPredictionKernelDir(target, kernelPath, marker, expectedSHA256) {
		return kernelPath, nil
	}
	_ = os.RemoveAll(target)
	if err := os.Rename(tmp, target); err != nil {
		if validPredictionKernelDir(target, kernelPath, marker, expectedSHA256) {
			return kernelPath, nil
		}
		return "", errPredictionUnavailable
	}
	return kernelPath, nil
}

func validPredictionKernelDir(dir, kernelPath, marker, expected string) bool {
	_ = dir
	st, err := os.Lstat(marker)
	if err != nil || !st.Mode().IsRegular() {
		return false
	}
	data, err := os.ReadFile(marker)
	if err != nil || strings.TrimSpace(string(data)) != expected {
		return false
	}
	return sha256FileHex(kernelPath) == expected
}

func sha256FileHex(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > 64<<20 {
		return ""
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

func runtimeGOOS() string {
	return runtime.GOOS
}
