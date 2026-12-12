package platform

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var asideSuffix = regexp.MustCompile(`^(?:[0-9]{19}|[A-Z2-7]{26})$`)

func SweepFileAsides(root *os.Root, target string) {
	dir := filepath.Dir(target)
	file, err := root.Open(dir)
	if err != nil {
		return
	}
	defer file.Close()
	prefix := filepath.Base(target) + ".old."
	for {
		names, err := file.Readdirnames(64)
		for _, name := range names {
			if suffix, ok := strings.CutPrefix(name, prefix); ok && asideSuffix.MatchString(suffix) {
				path := filepath.Join(dir, name)
				if info, err := root.Lstat(path); err == nil && info.Mode().IsRegular() {
					_ = root.Remove(path)
				}
			}
		}
		if err != nil {
			return
		}
	}
}

// ReplaceStagedFile handles Windows executables that can be moved aside
// while a running process still prevents replacement in place.
func ReplaceStagedFile(root *os.Root, target, staged string, attempts int, delay time.Duration) error {
	if info, err := root.Lstat(staged); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("missing or invalid staged file %s", filepath.Base(staged))
	}
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if lastErr = replaceOnce(root, target, staged, root.Rename); lastErr == nil {
			SweepFileAsides(root, target)
			return nil
		}
		if attempt+1 < attempts {
			time.Sleep(delay)
		}
	}
	return fmt.Errorf("replace locked file %s: %w", filepath.Base(target), lastErr)
}

func replaceOnce(root *os.Root, target, staged string, rename func(string, string) error) error {
	err := rename(staged, target)
	if err == nil {
		return nil
	}
	if info, statErr := root.Lstat(target); statErr != nil || !info.Mode().IsRegular() {
		return err
	}
	aside := target + ".old." + rand.Text()
	if err := rename(target, aside); err != nil {
		return err
	}
	if err := rename(staged, target); err != nil {
		return errors.Join(err, rename(aside, target))
	}
	_ = root.Remove(aside)
	return nil
}
