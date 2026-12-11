package main

import (
	"archive/zip"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/wssz527/kimiwork-plus/assets/icon"
	"github.com/wssz527/kimiwork-plus/internal/platform"
)

const (
	installerMetaEntry = ".installer-meta.json"
	maxPayloadEntries  = 128
	maxPayloadBytes    = 512 << 20 // 512 MiB
)

type installerMeta struct {
	Version  string `json:"version"`
	BuildID  string `json:"buildId"`
	StubSize int64  `json:"stubSize"`
}

func inspectPayload(exePath string) (installerMeta, []string, error) {
	f, err := os.Open(exePath)
	if err != nil {
		return installerMeta{}, nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return installerMeta{}, nil, err
	}
	zr, err := zip.NewReader(f, info.Size())
	if err != nil {
		return installerMeta{}, nil, fmt.Errorf("installer payload missing or invalid: %w", err)
	}
	if len(zr.File) == 0 || len(zr.File) > maxPayloadEntries {
		return installerMeta{}, nil, fmt.Errorf("unexpected payload entry count: %d", len(zr.File))
	}
	var meta installerMeta
	files := make([]string, 0, len(zr.File))
	for _, entry := range zr.File {
		if entry.Name == installerMetaEntry {
			rc, err := entry.Open()
			if err != nil {
				return installerMeta{}, nil, err
			}
			raw, readErr := io.ReadAll(io.LimitReader(rc, 64<<10))
			_ = rc.Close()
			if readErr != nil {
				return installerMeta{}, nil, readErr
			}
			if err := json.Unmarshal(raw, &meta); err != nil {
				return installerMeta{}, nil, err
			}
			continue
		}
		if entry.FileInfo().IsDir() {
			continue
		}
		files = append(files, entry.Name)
	}
	return meta, files, nil
}

func extractPayload(exePath, destDir string) (installerMeta, []string, error) {
	f, err := os.Open(exePath)
	if err != nil {
		return installerMeta{}, nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return installerMeta{}, nil, err
	}
	zr, err := zip.NewReader(f, info.Size())
	if err != nil {
		return installerMeta{}, nil, fmt.Errorf("open payload archive: %w", err)
	}
	if len(zr.File) == 0 || len(zr.File) > maxPayloadEntries {
		return installerMeta{}, nil, fmt.Errorf("unexpected payload entry count: %d", len(zr.File))
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return installerMeta{}, nil, err
	}
	cleanRoot := filepath.Clean(destDir)
	root, err := openInstallRoot(cleanRoot)
	if err != nil {
		return installerMeta{}, nil, err
	}
	defer root.Close()

	var meta installerMeta
	var total int64
	extracted := make([]string, 0, len(zr.File))

	for _, entry := range zr.File {
		if entry.Name == installerMetaEntry {
			rc, err := entry.Open()
			if err != nil {
				return installerMeta{}, nil, err
			}
			raw, readErr := io.ReadAll(io.LimitReader(rc, 64<<10))
			_ = rc.Close()
			if readErr != nil {
				return installerMeta{}, nil, readErr
			}
			if err := json.Unmarshal(raw, &meta); err != nil {
				return installerMeta{}, nil, err
			}
			continue
		}
		if !entry.Mode().IsRegular() && !entry.FileInfo().IsDir() {
			return installerMeta{}, nil, fmt.Errorf("unsupported file type in payload: %s", entry.Name)
		}
		target, err := safePayloadJoin(cleanRoot, entry.Name)
		if err != nil {
			return installerMeta{}, nil, err
		}
		relative, err := filepath.Rel(cleanRoot, target)
		if err != nil {
			return installerMeta{}, nil, err
		}
		if entry.FileInfo().IsDir() {
			if err := root.MkdirAll(relative, 0o755); err != nil {
				return installerMeta{}, nil, err
			}
			continue
		}
		if err := root.MkdirAll(filepath.Dir(relative), 0o755); err != nil {
			return installerMeta{}, nil, err
		}

		rc, err := entry.Open()
		if err != nil {
			return installerMeta{}, nil, err
		}
		n, writeErr := writePayloadEntryAtomic(root, relative, rc, maxPayloadBytes-total, false)
		_ = rc.Close()
		if writeErr != nil {
			return installerMeta{}, nil, writeErr
		}
		total += n
		if total > maxPayloadBytes {
			return installerMeta{}, nil, errors.New("payload exceeds size limit")
		}
		extracted = append(extracted, target)
	}

	if len(extracted) == 0 {
		return installerMeta{}, nil, errors.New("installer payload contained no files")
	}
	return meta, extracted, nil
}

func openInstallRoot(path string) (*os.Root, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode().Type() != os.ModeDir {
		return nil, errors.New("invalid install directory")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		_ = root.Close()
		return nil, errors.New("install directory changed while opening")
	}
	return root, nil
}

func safePayloadJoin(root, name string) (string, error) {
	if name == "" || strings.ContainsAny(name, "\\:*?\"<>|") {
		return "", fmt.Errorf("invalid payload path: %s", name)
	}
	name = strings.TrimSuffix(name, "/")
	for component := range strings.SplitSeq(name, "/") {
		if component == "" || strings.HasSuffix(component, ".") || strings.HasSuffix(component, " ") ||
			strings.ContainsFunc(component, func(r rune) bool { return r < 0x20 }) || reservedWindowsDevice(component) {
			return "", fmt.Errorf("invalid payload path: %s", name)
		}
	}
	return filepath.Join(root, filepath.FromSlash(name)), nil
}

func reservedWindowsDevice(component string) bool {
	stem, _, _ := strings.Cut(component, ".")
	stem = strings.ToUpper(strings.TrimRight(stem, " "))
	switch stem {
	case "CON", "NUL", "PRN", "AUX", "CONIN$", "CONOUT$":
		return true
	}
	if strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT") {
		switch stem[3:] {
		case "1", "2", "3", "4", "5", "6", "7", "8", "9", "¹", "²", "³":
			return true
		}
	}
	return false
}

func writePayloadEntryAtomic(root *os.Root, target string, r io.Reader, remaining int64, requireFull bool) (int64, error) {
	if remaining < 0 {
		return 0, errors.New("payload exceeds size limit")
	}
	tmp := filepath.Join(filepath.Dir(target), ".install-"+rand.Text()+".tmp")
	out, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		return 0, err
	}
	defer root.Remove(tmp)
	n, err := io.Copy(out, io.LimitReader(r, remaining+1))
	if err == nil {
		if n > remaining {
			err = errors.New("payload exceeds size limit")
		}
		if requireFull && n < remaining {
			err = io.ErrUnexpectedEOF
		}
	}
	if err == nil {
		err = out.Sync()
	}
	if err = errors.Join(err, out.Close()); err != nil {
		return 0, err
	}
	return n, replaceTargetWithAside(root, target, tmp)
}

func replaceTargetWithAside(root *os.Root, target, staged string) error {
	platform.SweepFileAsides(root, target)
	const maxAttempts = 10
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := root.Rename(staged, target); err == nil {
			return nil
		} else {
			lastErr = err
		}
		info, err := root.Lstat(target)
		if err == nil && info.Mode().IsRegular() {
			aside := target + ".old." + rand.Text()
			if err := root.Rename(target, aside); err == nil {
				if err := root.Rename(staged, target); err == nil {
					_ = root.Remove(aside)
					return nil
				} else {
					lastErr = errors.Join(err, root.Rename(aside, target))
				}
			} else {
				lastErr = err
			}
		} else if err != nil {
			lastErr = err
		}
		if attempt+1 < maxAttempts {
			time.Sleep(150 * time.Millisecond)
		}
	}
	return fmt.Errorf("replace locked file %s: %w", filepath.Base(target), lastErr)
}

func copyUninstallerStub(exePath, destPath string, stubSize int64) error {
	in, err := os.Open(exePath)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	copyBytes := info.Size()
	if stubSize > 0 && stubSize <= info.Size() {
		copyBytes = stubSize
	}
	root, err := openInstallRoot(filepath.Dir(destPath))
	if err != nil {
		return err
	}
	defer root.Close()
	_, err = writePayloadEntryAtomic(root, filepath.Base(destPath), io.LimitReader(in, copyBytes), copyBytes, true)
	return err
}

func verifyPEIcon(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	summary, err := icon.InspectPEIcons(raw)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if !slices.Contains(summary.GroupIconIDs, icon.AppIconResourceID) || len(summary.IconIDs) == 0 {
		return fmt.Errorf("%s: missing embedded icon group %d (groups=%v icons=%v)", path, icon.AppIconResourceID, summary.GroupIconIDs, summary.IconIDs)
	}
	return nil
}

func normalizeWindowsDir(dir string) string {
	cleaned := strings.ReplaceAll(strings.TrimSpace(dir), "/", `\`)
	cleaned = strings.TrimRight(cleaned, `\`)
	if len(cleaned) == 2 && cleaned[1] == ':' {
		return cleaned + `\`
	}
	return cleaned
}

func normalizeWindowsDirPrefix(dir string) string { return platform.WindowsDirectoryPrefix(dir) }

func buildStopDesktopScript(installDir string) string {
	return platform.WindowsStopProcessScript(installDir, "KimiWorkPlus", "gateway-daemon")
}

func buildSelfDeleteScript(installDir string) string {
	cleanDir := normalizeWindowsDir(installDir)
	prefix := normalizeWindowsDirPrefix(installDir)
	if cleanDir == "" || prefix == "" {
		return ""
	}
	uninstallExe := prefix + "uninstall.exe"
	return fmt.Sprintf(
		`$dir = %s; $exe = %s; for ($i = 0; $i -lt 20; $i++) { Start-Sleep -Milliseconds 300; if (Test-Path -LiteralPath $exe) { Remove-Item -LiteralPath $exe -Force -ErrorAction SilentlyContinue }; if (-not (Test-Path -LiteralPath $exe)) { break } }; try { if ((Test-Path -LiteralPath $dir) -and ((Get-ChildItem -LiteralPath $dir -Force -ErrorAction Stop | Measure-Object).Count -eq 0)) { Remove-Item -LiteralPath $dir -Force -ErrorAction SilentlyContinue } } catch {}`,
		platform.PowerShellLiteral(cleanDir), platform.PowerShellLiteral(uninstallExe),
	)
}
