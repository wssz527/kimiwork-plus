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

func preparePredictionKernel(stateDir string, install Installation) (string, error) {
	if filepath.IsAbs(stateDir) == false || filepath.IsAbs(install.Archive) == false {
		return "", errPredictionUnavailable
	}
	resources := filepath.Join(filepath.Dir(install.Archive), "resources")
	unpacked := filepath.Join(resources, "daimon-bundle", filepath.FromSlash(predictionKernelRel))
	if st, err := os.Lstat(unpacked); err == nil && st.Mode().IsRegular() {
		return unpacked, nil
	}
	expected := predictionKernelHashes[runtimeGOOS()]
	if expected == "" {
		return "", errPredictionUnavailable
	}
	return extractPredictionKernel(stateDir, filepath.Join(resources, "daimon-core.tar.gz"), expected)
}

func extractPredictionKernel(stateDir, archive, expectedSHA256 string) (string, error) {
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
	if err := unpackPredictionTarGz(archive, tmp); err != nil {
		return "", errPredictionUnavailable
	}
	innerKernel := filepath.Join(tmp, filepath.FromSlash(predictionKernelRel))
	if sha256FileHex(innerKernel) != expectedSHA256 {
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
	if entries, err := os.ReadDir(base); err == nil {
		for _, e := range entries {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") && e.Name() != tag {
				_ = os.RemoveAll(filepath.Join(base, e.Name()))
			}
		}
	}
	return kernelPath, nil
}

func validPredictionKernelDir(dir, kernelPath, marker, expected string) bool {
	st, err := os.Lstat(marker)
	if err != nil || !st.Mode().IsRegular() {
		return false
	}
	return sha256FileHex(kernelPath) == expected
}

func unpackPredictionTarGz(archive, dst string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(io.LimitReader(f, 96<<20))
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	const maxEntries = 10000
	var totalBytes int64
	entries := 0
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		entries++
		if entries > maxEntries || hdr.Size < 0 || totalBytes+hdr.Size > 256<<20 {
			return errPredictionUnavailable
		}
		clean := filepath.FromSlash(strings.TrimPrefix(filepath.ToSlash(hdr.Name), "./"))
		if clean == "." || filepath.IsAbs(clean) || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || clean == ".." {
			return errPredictionUnavailable
		}
		full := filepath.Join(dst, clean)
		rel, err := filepath.Rel(dst, full)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return errPredictionUnavailable
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(full, 0o700); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
				return err
			}
			out, err := os.OpenFile(full, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
			if err != nil {
				return err
			}
			written, copyErr := io.Copy(out, io.LimitReader(tr, hdr.Size+1))
			closeErr := out.Close()
			totalBytes += written
			if copyErr != nil || closeErr != nil || written != hdr.Size || totalBytes > 256<<20 {
				return errPredictionUnavailable
			}
		default:
			return errPredictionUnavailable
		}
	}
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
