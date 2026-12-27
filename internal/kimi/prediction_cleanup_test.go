package kimi

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestPredictionConfigAvailabilityHonoursOfficialTOML(t *testing.T) {
	home := t.TempDir()
	paths, err := newConfigPaths(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(paths.homeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		`prompt_prediction = true`,
		`prompt_prediction = false`,
		`[experimental]` + "\n" + `prompt_prediction = false`,
		`[broken`,
	} {
		if err := os.WriteFile(paths.configPath, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if predictionConfigAvailable(home) {
			t.Fatalf("accepted %q", raw)
		}
	}
	if err := os.WriteFile(paths.configPath, []byte(`default_model = "model"`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !predictionConfigAvailable(home) {
		t.Fatal("valid config rejected")
	}
}

func TestCleanupPredictionHomesOnlyRemovesOwnedDeadDirs(t *testing.T) {
	state := t.TempDir()
	for _, name := range []string{
		".prediction-" + strconv.Itoa(os.Getpid()) + "-owner",
		".prediction-999999999-other",
		".prediction-keep",
	} {
		dir := filepath.Join(state, name)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".kwp-prediction-owner"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	CleanupPredictionHomes(state)
	entries, err := os.ReadDir(state)
	if err != nil || len(entries) != 2 {
		t.Fatalf("entries=%v err=%v", entries, err)
	}
	for _, e := range entries {
		if e.Name() == ".prediction-999999999-other" {
			t.Fatal("dead process dir survived")
		}
	}
}
