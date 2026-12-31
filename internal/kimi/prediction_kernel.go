package kimi

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const predictionKernelRel = "app/daimon/dist/kimi-code-v2/kernel-bundle.mjs"

// extractPredictionKernelMember streams a tar.gz and extracts only the inner
// kernel bundle. Every archive entry header is validated for path traversal so
// hostile archives are rejected (matching our existing safety contract), but
// unrelated files, symlinks or large dependencies are never written to disk and
// never cause failure. Returns the sha256 of the extracted member.
func extractPredictionKernelMember(archive, dst string) (string, error) {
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
	entries := 0
	found := false
	var digest string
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
		clean := filepath.FromSlash(strings.TrimPrefix(filepath.ToSlash(hdr.Name), "./"))
		if clean == "." || filepath.IsAbs(clean) || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || clean == ".." ||
			strings.Contains(hdr.Name, `\`) {
			return "", errPredictionUnavailable
		}
		rel := filepath.ToSlash(clean)
		if rel != predictionKernelRel {
			continue
		}
		if hdr.Typeflag != tar.TypeReg || hdr.Size <= 0 || hdr.Size > 32<<20 {
			return "", errPredictionUnavailable
		}
		if found {
			// A duplicate kernel member would be ambiguous; fail closed.
			return "", errPredictionUnavailable
		}
		found = true
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return "", err
		}
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return "", err
		}
		h := sha256.New()
		written, copyErr := io.Copy(io.MultiWriter(out, h), io.LimitReader(tr, hdr.Size+1))
		closeErr := out.Close()
		if copyErr != nil || closeErr != nil || written != hdr.Size {
			return "", errPredictionUnavailable
		}
		digest = hex.EncodeToString(h.Sum(nil))
	}
	if !found {
		return "", errPredictionUnavailable
	}
	return digest, nil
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
	// Compute the digest in a throwaway temp dir first so the cache directory is
	// named by the actual digest of the currently installed kernel.
	tmpProbe, err := os.MkdirTemp("", "kwp-kernel-digest-*")
	if err != nil {
		return "", errPredictionUnavailable
	}
	defer os.RemoveAll(tmpProbe)
	expected, err := extractPredictionKernelMember(archivePath, filepath.Join(tmpProbe, "kernel.mjs"))
	if err != nil || len(expected) < 16 {
		return "", errPredictionUnavailable
	}
	return extractPredictionKernel(stateDir, archivePath, expected)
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
	gotDigest, err := extractPredictionKernelMember(archive, filepath.Join(tmp, "kernel.mjs"))
	if err != nil || gotDigest != expectedSHA256 {
		return "", errPredictionUnavailable
	}
	innerKernel := filepath.Join(tmp, "kernel.mjs")
	if err := os.MkdirAll(filepath.Dir(filepath.Join(tmp, filepath.FromSlash(predictionKernelRel))), 0o700); err != nil {
		return "", errPredictionUnavailable
	}
	if err := os.Rename(innerKernel, filepath.Join(tmp, filepath.FromSlash(predictionKernelRel))); err != nil {
		return "", errPredictionUnavailable
	}
	if err := os.WriteFile(filepath.Join(tmp, ".kwp-kernel-verified"), []byte(expectedSHA256+"\n"), 0o600); err != nil {
		return "", errPredictionUnavailable
	}
	if validPredictionKernelDir(target, kernelPath, marker, expectedSHA256) {
		return kernelPath, nil
	}
	if err := os.Rename(tmp, target); err != nil {
		if validPredictionKernelDir(target, kernelPath, marker, expectedSHA256) {
			return kernelPath, nil
		}
		// Another writer may hold a conflicting temp rename; try once after removing
		// only our own unverified target if it lacks the verification marker.
		_ = os.RemoveAll(target)
		if renameErr := os.Rename(tmp, target); renameErr != nil {
			if validPredictionKernelDir(target, kernelPath, marker, expectedSHA256) {
				return kernelPath, nil
			}
			return "", errPredictionUnavailable
		}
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
