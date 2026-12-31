package kimi

import (
	"archive/tar"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Work ships Git for Windows independently of the core archive. Instead of
// pinning exact DLL digests (which change across Git builds), bundled shells
// are accepted from Work's own directories or extracted from Work's official
// daimon-git.tar.gz after PE-binary structural checks and live startup checks.

func predictionLocalPath(path string) bool {
	return filepath.IsAbs(path) && !isUNCPath(path) && !strings.ContainsAny(path, "\r\n\x00")
}

func isPEBinary(data []byte) bool {
	if len(data) < 1024 || data[0] != 'M' || data[1] != 'Z' {
		return false
	}
	// e_lfanew at 0x3c (uint32 LE)
	lfanew := uint32(data[0x3c]) | uint32(data[0x3d])<<8 | uint32(data[0x3e])<<16 | uint32(data[0x3f])<<24
	if lfanew < 0x40 || uint64(lfanew)+4 > uint64(len(data)) {
		return false
	}
	off := int(lfanew)
	return data[off] == 'P' && data[off+1] == 'E' && data[off+2] == 0 && data[off+3] == 0
}

func predictionBash(path string) bool {
	if !predictionLocalPath(path) || !strings.EqualFold(filepath.Base(path), "bash.exe") || strings.EqualFold(filepath.Base(filepath.Dir(path)), "System32") {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

func validBundledGitPair(dir string) bool {
	bashPath := filepath.Join(dir, "bash.exe")
	dllPath := filepath.Join(dir, "msys-2.0.dll")
	if !predictionBash(bashPath) {
		return false
	}
	bashData, err1 := readFileBounded(bashPath, 8<<20)
	dllData, err2 := readFileBounded(dllPath, 16<<20)
	if err1 != nil || err2 != nil {
		return false
	}
	return isPEBinary(bashData) && isPEBinary(dllData)
}

func readFileBounded(path string, max int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() <= 0 || st.Size() > max {
		return nil, errPredictionUnavailable
	}
	return io.ReadAll(io.LimitReader(f, max+1))
}

func predictionBundledBash(dir string) string {
	if validBundledGitPair(dir) {
		return filepath.Join(dir, "bash.exe")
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
	if predictionLocalPath(dir) {
		if bash := extractPredictionBash(filepath.Join(resources, "daimon-git.tar.gz"), dir); bash != "" {
			return bash
		}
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
	bin := filepath.Join(dir, "git", "usr", "bin")
	if validBundledGitPair(bin) {
		return filepath.Join(bin, "bash.exe")
	}
	file, err := os.Open(archive)
	if err != nil {
		return ""
	}
	defer file.Close()
	gz, err := gzip.NewReader(io.LimitReader(file, 192<<20))
	if err != nil {
		return ""
	}
	defer gz.Close()
	tr := tar.NewReader(io.LimitReader(gz, 128<<20))
	if os.MkdirAll(bin, 0700) != nil {
		return ""
	}
	needed := map[string]int64{
		"runtime/git/usr/bin/bash.exe":     8 << 20,
		"runtime/git/usr/bin/msys-2.0.dll": 16 << 20,
	}
	copied := map[string][]byte{}
	for range 12000 {
		h, err := tr.Next()
		if err != nil {
			return ""
		}
		name := strings.TrimPrefix(filepath.ToSlash(h.Name), "./")
		limit, ok := needed[name]
		if !ok {
			continue
		}
		if h.Typeflag != tar.TypeReg || h.Size <= 0 || h.Size > limit {
			return ""
		}
		data, err := io.ReadAll(io.LimitReader(tr, h.Size+1))
		if err != nil || int64(len(data)) != h.Size || !isPEBinary(data) {
			return ""
		}
		copied[name] = data
		delete(needed, name)
		if len(needed) == 0 {
			for _, entry := range []struct{ name, file string }{
				{"runtime/git/usr/bin/bash.exe", "bash.exe"},
				{"runtime/git/usr/bin/msys-2.0.dll", "msys-2.0.dll"},
			} {
				if os.WriteFile(filepath.Join(bin, entry.file), copied[entry.name], 0600) != nil {
					return ""
				}
			}
			if !validBundledGitPair(bin) {
				return ""
			}
			return filepath.Join(bin, "bash.exe")
		}
	}
	return ""
}
