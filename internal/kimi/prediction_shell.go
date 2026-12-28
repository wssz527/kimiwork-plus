package kimi

import (
	"archive/tar"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// The audited Windows Work package contains Git independently of the core
// archive. Only these two files are needed by its standalone MSYS Bash.
const (
	predictionBashHash = "92cff5f145d42f85b55aa3be8d3ad9827844a21ec4fbeaa1ddfe1dd4d76c6474"
	predictionMSYSHash = "13f0b0dc94588766ecfa1867f1a00061508ba1dc62f5b8e858ac59f01e358aa0"
)

func predictionLocalPath(path string) bool {
	return filepath.IsAbs(path) && !isUNCPath(path) && !strings.ContainsAny(path, "\r\n\x00")
}

func predictionBash(path string) bool {
	if !predictionLocalPath(path) || !strings.EqualFold(filepath.Base(path), "bash.exe") || strings.EqualFold(filepath.Base(filepath.Dir(path)), "System32") {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

func predictionBundledBash(dir string) string {
	bash := filepath.Join(dir, "bash.exe")
	if predictionBash(bash) && sha256FileHex(bash) == predictionBashHash && sha256FileHex(filepath.Join(dir, "msys-2.0.dll")) == predictionMSYSHash {
		return bash
	}
	return ""
}

func predictionWindowsShell(profile, home, resources, dir string) string {
	if explicit := strings.TrimSpace(os.Getenv("KIMI_SHELL_PATH")); predictionBash(explicit) {
		return explicit
	}
	roots := []string{profile, resources}
	for _, path := range []string{home, resources} {
		if volume := filepath.VolumeName(path); predictionLocalPath(path) && len(volume) == 2 && !strings.EqualFold(volume, filepath.VolumeName(profile)) {
			roots = append(roots, filepath.Join(volume+`\`, "KimiData"))
		}
	}
	for _, root := range roots {
		if predictionLocalPath(root) {
			if bash := predictionBundledBash(filepath.Join(root, "daimon-bundle", "runtime", "git", "usr", "bin")); bash != "" {
				return bash
			}
		}
	}
	if bash := extractPredictionBash(filepath.Join(resources, "daimon-git.tar.gz"), dir); bash != "" {
		return bash
	}
	gitRoots := []string{filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Git")}
	for _, entry := range filepath.SplitList(os.Getenv("PATH")) {
		entry = filepath.Clean(entry)
		if !predictionLocalPath(entry) || !(strings.EqualFold(filepath.Base(entry), "cmd") || strings.EqualFold(filepath.Base(entry), "bin")) {
			continue
		}
		if info, err := os.Lstat(filepath.Join(entry, "git.exe")); err == nil && info.Mode().IsRegular() {
			gitRoots = append(gitRoots, filepath.Dir(entry))
		}
	}
	for _, root := range gitRoots {
		for _, bin := range []string{"bin", "usr/bin"} {
			if bash := filepath.Join(root, bin, "bash.exe"); predictionBash(bash) {
				return bash
			}
		}
	}
	return ""
}

func extractPredictionBash(archive, dir string) string {
	if !predictionLocalPath(archive) || !predictionLocalPath(dir) {
		return ""
	}
	file, err := os.Open(archive)
	if err != nil {
		return ""
	}
	defer file.Close()
	gz, err := gzip.NewReader(io.LimitReader(file, 144<<20))
	if err != nil {
		return ""
	}
	defer gz.Close()
	tr := tar.NewReader(io.LimitReader(gz, 96<<20))
	bin := filepath.Join(dir, "git", "usr", "bin")
	if os.MkdirAll(bin, 0700) != nil {
		return ""
	}
	needed := map[string]string{
		"runtime/git/usr/bin/bash.exe":     predictionBashHash,
		"runtime/git/usr/bin/msys-2.0.dll": predictionMSYSHash,
	}
	for range 6000 {
		h, err := tr.Next()
		if err != nil {
			return ""
		}
		name := strings.TrimPrefix(h.Name, "./")
		hash, ok := needed[name]
		if !ok {
			continue
		}
		if h.Typeflag != tar.TypeReg || h.Size <= 0 || h.Size > 4<<20 {
			return ""
		}
		data, err := io.ReadAll(tr)
		if err != nil || sha256Hex(string(data)) != hash || os.WriteFile(filepath.Join(bin, filepath.Base(name)), data, 0600) != nil {
			return ""
		}
		delete(needed, name)
		if len(needed) == 0 {
			return filepath.Join(bin, "bash.exe")
		}
	}
	return ""
}
