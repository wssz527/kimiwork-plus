package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func FuzzSafePayloadJoin(f *testing.F) {
	const valid = "resources/real file.bin"
	f.Add(valid)
	root := f.TempDir()
	for _, rejected := range []string{"../outside", `..\outside`, "/absolute", "C:/absolute", "C:relative", "res/NUL.txt", "AUX", "res/COM9.log", "LPT1/x", "trailing.", "trailing ", "CONIN$.txt"} {
		f.Add(rejected)
		if _, err := safePayloadJoin(root, rejected); err == nil {
			f.Fatalf("unsafe payload name accepted: %q", rejected)
		}
	}
	f.Fuzz(func(t *testing.T, name string) {
		target, err := safePayloadJoin(root, name)
		if err != nil {
			if name == valid {
				t.Fatal(err)
			}
			return
		}
		relative, err := filepath.Rel(root, target)
		if err != nil || !filepath.IsLocal(relative) || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			t.Fatalf("accepted a path outside the destination: %q", name)
		}
	})
}
