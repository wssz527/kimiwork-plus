package platform

import (
	"os"
	"path/filepath"
	"strings"
)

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
			if strings.HasPrefix(name, prefix) {
				_ = root.Remove(filepath.Join(dir, name))
			}
		}
		if err != nil {
			return
		}
	}
}
