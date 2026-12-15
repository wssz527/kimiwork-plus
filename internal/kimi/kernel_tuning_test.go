package kimi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestKernelTuningOfficialDefaultConstants(t *testing.T) {
	if OfficialCompactionRatio != 0.85 {
		t.Fatalf("OfficialCompactionRatio = %v", OfficialCompactionRatio)
	}
	if OfficialReservedContext != 50000 {
		t.Fatalf("OfficialReservedContext = %d", OfficialReservedContext)
	}
	if OfficialImageMaxEdgePx != 2000 {
		t.Fatalf("OfficialImageMaxEdgePx = %d", OfficialImageMaxEdgePx)
	}
	if OfficialImageReadByteBudget != 262144 {
		t.Fatalf("OfficialImageReadByteBudget = %d", OfficialImageReadByteBudget)
	}
	if OfficialSubagentTimeoutMs != 7200000 {
		t.Fatalf("OfficialSubagentTimeoutMs = %d", OfficialSubagentTimeoutMs)
	}
}

func TestKernelTuningRequiresExplicitAbsolutePaths(t *testing.T) {
	if _, err := NewKernelTuningConfig("", t.TempDir()); err == nil {
		t.Fatal("empty stateDir accepted")
	}
	if _, err := NewKernelTuningConfig("relative", t.TempDir()); err == nil {
		t.Fatal("relative stateDir accepted")
	}
	if _, err := NewKernelTuningConfig(t.TempDir(), ""); err == nil {
		t.Fatal("empty kimiHome accepted")
	}
	if _, err := NewKernelTuningConfig(t.TempDir(), "relative"); err == nil {
		t.Fatal("relative kimiHome accepted")
	}
}

func TestContextPolicyPreservesExistingHeaderOnRelease(t *testing.T) {
	for _, original := range []string{"[loop_control]", "[loop_control]\n"} {
		home, dir := nativeHome(t)
		writeConfig(t, home, original)
		cfg, err := NewContextPolicyConfig(dir, home)
		if err != nil {
			t.Fatal(err)
		}
		ratio, reserved := 0.75, int64(16000)
		if got := cfg.Update(ContextPolicy{Mode: "custom", ReservedTokens: &reserved}); got.State != NativeStateFileApplied {
			t.Fatal(got)
		}
		if got := cfg.Update(ContextPolicy{Mode: "custom", TriggerRatio: &ratio, ReservedTokens: &reserved}); got.State != NativeStateFileApplied {
			t.Fatal(got)
		}
		if got := cfg.Update(ContextPolicy{Mode: "inherit"}); got.State != NativeStateRestored || readConfig(t, home) != original {
			t.Fatalf("not restored: %+v %q", got, readConfig(t, home))
		}
	}
}

func TestKernelTuningTerminalHeaderAndReceiptScope(t *testing.T) {
	home, dir := nativeHome(t)
	const original = "[general]\r\nname = 'test'\r\n[image]"
	writeConfig(t, home, original)
	cfg, err := NewKernelTuningConfig(dir, home)
	if err != nil {
		t.Fatal(err)
	}
	edge := 1024
	policy := KernelTuningPolicy{ImageMode: "custom", ImageMaxEdgePx: &edge}
	if got := cfg.Update(policy); got.State != NativeStateFileApplied {
		t.Fatal(got)
	}
	applied := readConfig(t, home)
	if !strings.Contains(applied, "[image]\r\nmax_edge_px = 1024") {
		t.Fatalf("invalid TOML %q", applied)
	}
	other, _ := nativeHome(t)
	writeConfig(t, other, applied)
	otherConfig, err := NewKernelTuningConfig(dir, other)
	if err != nil {
		t.Fatal(err)
	}
	if got := otherConfig.Update(KernelTuningPolicy{}); got.State != NativeStateConflict || readConfig(t, other) != applied {
		t.Fatalf("foreign receipt accepted: %+v", got)
	}
	if got := cfg.Update(KernelTuningPolicy{}); got.State != NativeStateRestored || readConfig(t, home) != original {
		t.Fatalf("restore: %+v, %q", got, readConfig(t, home))
	}
}

func TestKernelTuningInheritNeverWritesConfig(t *testing.T) {
	kimiHome, stateDir := nativeHome(t)
	cfgPath := filepath.Join(kimiHome, "runtime", "kimi-code", "home", "config.toml")
	cfg, err := NewKernelTuningConfig(stateDir, kimiHome)
	if err != nil {
		t.Fatal(err)
	}

	// Missing config.toml stays missing under State() and inherit Update().
	st := cfg.State()
	if st.State != NativeStateWaiting || st.Reason != "config_missing" {
		t.Fatalf("missing config state = %+v", st)
	}
	up := cfg.Update(KernelTuningPolicy{})
	if up.State != NativeStateInherit || up.Mode != KernelTuningModeInherit {
		t.Fatalf("inherit on missing config = %+v", up)
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatalf("inherit unexpectedly created config.toml: %v", err)
	}

	// Existing config.toml stays untouched byte-for-byte under inherit.
	writeConfig(t, kimiHome, baseConfig)
	if st := cfg.State(); st.State != NativeStateInherit || st.Mode != KernelTuningModeInherit {
		t.Fatalf("state on clean config = %+v", st)
	}
	if up := cfg.Update(KernelTuningPolicy{ImageMode: KernelTuningModeInherit, SubagentMode: KernelTuningModeInherit}); up.State != NativeStateInherit {
		t.Fatalf("inherit update = %+v", up)
	}
	if got := readConfig(t, kimiHome); got != baseConfig {
		t.Fatalf("inherit modified config.toml:\n%q", got)
	}
	if _, err := os.Stat(filepath.Join(stateDir, kernelTuningReceipt)); !os.IsNotExist(err) {
		t.Fatalf("inherit wrote receipt unexpectedly: %v", err)
	}
}

func TestKernelTuningBlockRoundTripAcrossRestartsAndCRLF(t *testing.T) {
	kimiHome, stateDir := nativeHome(t)
	original := "[general]\r\nlanguage = \"en\"\r\n\r\n[secondary_model.models]\r\n\"byok-kth-kimi/kimi-a\" = \"A\""
	writeConfig(t, kimiHome, original)

	first, err := NewKernelTuningConfig(stateDir, kimiHome)
	if err != nil {
		t.Fatal(err)
	}
	px := 1536
	tmo := int64(3600000)
	applied := first.Update(KernelTuningPolicy{
		ImageMode:         KernelTuningModeCustom,
		ImageMaxEdgePx:    &px,
		SubagentMode:      KernelTuningModeCustom,
		SubagentTimeoutMs: &tmo,
	})
	if applied.State != NativeStateFileApplied || applied.Layout != "block" || applied.Mode != KernelTuningModeCustom {
		t.Fatalf("apply = %+v", applied)
	}
	text := readConfig(t, kimiHome)
	for _, want := range []string{
		kernelTuningBlockBegin,
		"[image]",
		"max_edge_px = 1536",
		"[subagent]",
		"timeout_ms = 3600000",
		kernelTuningBlockEnd,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "[subagents]") {
		t.Fatalf("must write singular [subagent], not [subagents]:\n%s", text)
	}
	if strings.Contains(strings.ReplaceAll(text, "\r\n", ""), "\n") {
		t.Fatalf("bare LF introduced into CRLF config:\n%q", text)
	}

	// Second instance after restart observes exact policy and updates partial section.
	second, _ := NewKernelTuningConfig(stateDir, kimiHome)
	st := second.State()
	if st.State != NativeStateFileApplied || st.Layout != "block" || st.Policy == nil ||
		st.Policy.ImageMode != KernelTuningModeCustom || st.Policy.ImageMaxEdgePx == nil || *st.Policy.ImageMaxEdgePx != 1536 ||
		st.Policy.SubagentMode != KernelTuningModeCustom || st.Policy.SubagentTimeoutMs == nil || *st.Policy.SubagentTimeoutMs != 3600000 {
		t.Fatalf("state after restart = %+v", st)
	}

	// Switch image back to inherit while keeping subagent custom.
	tmo2 := int64(9000000)
	updated := second.Update(KernelTuningPolicy{
		ImageMode:         KernelTuningModeInherit,
		SubagentMode:      KernelTuningModeCustom,
		SubagentTimeoutMs: &tmo2,
	})
	if updated.State != NativeStateFileApplied || updated.Layout != "block" {
		t.Fatalf("partial update = %+v", updated)
	}
	text = readConfig(t, kimiHome)
	if strings.Contains(text, "[image]") || strings.Contains(text, "max_edge_px") {
		t.Fatalf("image section was not removed:\n%s", text)
	}
	if !strings.Contains(text, "[subagent]") || !strings.Contains(text, "timeout_ms = 9000000") {
		t.Fatalf("subagent update missing:\n%s", text)
	}

	// Third instance switches both to inherit: exact byte-for-byte restore & receipt removed.
	third, _ := NewKernelTuningConfig(stateDir, kimiHome)
	restored := third.Update(KernelTuningPolicy{
		ImageMode:    KernelTuningModeInherit,
		SubagentMode: KernelTuningModeInherit,
	})
	if restored.State != NativeStateRestored {
		t.Fatalf("restore = %+v", restored)
	}
	if got := readConfig(t, kimiHome); got != original {
		t.Fatalf("config not restored byte-for-byte:\n%q\nwant:\n%q", got, original)
	}
	if _, err := os.Stat(filepath.Join(stateDir, kernelTuningReceipt)); !os.IsNotExist(err) {
		t.Fatalf("receipt survived restore: %v", err)
	}
}

func TestKernelTuningValidationRangesAndModes(t *testing.T) {
	kimiHome, stateDir := nativeHome(t)
	writeConfig(t, kimiHome, baseConfig)
	cfg, _ := NewKernelTuningConfig(stateDir, kimiHome)

	intPtr := func(v int) *int { return &v }
	int64Ptr := func(v int64) *int64 { return &v }

	invalid := []KernelTuningPolicy{
		{ImageMode: "bogus"},
		{SubagentMode: "bogus"},
		{ImageMode: KernelTuningModeInherit, ImageMaxEdgePx: intPtr(2000)},
		{SubagentMode: KernelTuningModeInherit, SubagentTimeoutMs: int64Ptr(7200000)},
		{ImageMode: KernelTuningModeCustom},
		{SubagentMode: KernelTuningModeCustom},
		{ImageMode: KernelTuningModeCustom, ImageMaxEdgePx: intPtr(255)},
		{ImageMode: KernelTuningModeCustom, ImageMaxEdgePx: intPtr(8193)},
		{SubagentMode: KernelTuningModeCustom, SubagentTimeoutMs: int64Ptr(59999)},
		{SubagentMode: KernelTuningModeCustom, SubagentTimeoutMs: int64Ptr(14400001)},
	}
	for _, policy := range invalid {
		if st := cfg.Update(policy); st.State != NativeStateConflict || st.Reason != "invalid_policy" {
			t.Fatalf("policy %+v -> %+v, want invalid_policy", policy, st)
		}
	}

	// Boundary values succeed.
	for _, policy := range []KernelTuningPolicy{
		{ImageMode: KernelTuningModeCustom, ImageMaxEdgePx: intPtr(256), SubagentMode: KernelTuningModeCustom, SubagentTimeoutMs: int64Ptr(60000)},
		{ImageMode: KernelTuningModeCustom, ImageMaxEdgePx: intPtr(8192), SubagentMode: KernelTuningModeCustom, SubagentTimeoutMs: int64Ptr(14400000)},
	} {
		if st := cfg.Update(policy); st.State != NativeStateFileApplied {
			t.Fatalf("boundary policy %+v -> %+v", policy, st)
		}
	}
}

func TestKernelTuningConflictProtection(t *testing.T) {
	t.Run("modified block triggers block_modified conflict", func(t *testing.T) {
		kimiHome, stateDir := nativeHome(t)
		writeConfig(t, kimiHome, baseConfig)
		cfg, _ := NewKernelTuningConfig(stateDir, kimiHome)
		px := 1024
		if st := cfg.Update(KernelTuningPolicy{ImageMode: KernelTuningModeCustom, ImageMaxEdgePx: &px}); st.State != NativeStateFileApplied {
			t.Fatalf("apply = %+v", st)
		}
		tampered := strings.Replace(readConfig(t, kimiHome), "max_edge_px = 1024", "max_edge_px = 2048", 1)
		writeConfig(t, kimiHome, tampered)
		if st := cfg.State(); st.State != NativeStateConflict || st.Reason != "block_modified" {
			t.Fatalf("state after tamper = %+v", st)
		}
		px2 := 512
		if st := cfg.Update(KernelTuningPolicy{ImageMode: KernelTuningModeCustom, ImageMaxEdgePx: &px2}); st.State != NativeStateConflict || st.Reason != "block_modified" {
			t.Fatalf("update after tamper = %+v", st)
		}
	})

	t.Run("foreign [image] or [subagent] values are refused without overwriting", func(t *testing.T) {
		kimiHome, stateDir := nativeHome(t)
		orig := baseConfig + "\n[image]\nmax_edge_px = 1600 # user setting\n"
		writeConfig(t, kimiHome, orig)
		cfg, _ := NewKernelTuningConfig(stateDir, kimiHome)
		if st := cfg.State(); st.State != NativeStateConflict || st.Reason != "foreign_value" {
			t.Fatalf("state = %+v", st)
		}
		px := 1024
		if st := cfg.Update(KernelTuningPolicy{ImageMode: KernelTuningModeCustom, ImageMaxEdgePx: &px}); st.State != NativeStateConflict || st.Reason != "foreign_value" {
			t.Fatalf("update = %+v", st)
		}
		if readConfig(t, kimiHome) != orig {
			t.Fatal("foreign config was modified")
		}
	})

	t.Run("symlinked config.toml is refused", func(t *testing.T) {
		kimiHome, stateDir := nativeHome(t)
		writeConfig(t, kimiHome, baseConfig)
		cfgPath := filepath.Join(kimiHome, "runtime", "kimi-code", "home", "config.toml")
		realPath := filepath.Join(kimiHome, "real.toml")
		if err := os.Rename(cfgPath, realPath); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realPath, cfgPath); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		cfg, _ := NewKernelTuningConfig(stateDir, kimiHome)
		px := 1024
		if st := cfg.Update(KernelTuningPolicy{ImageMode: KernelTuningModeCustom, ImageMaxEdgePx: &px}); st.State != NativeStateConflict || st.Reason != "config_symlink" {
			t.Fatalf("symlink update = %+v", st)
		}
	})

	t.Run("unsupported table layouts are refused", func(t *testing.T) {
		for _, bad := range []string{
			baseConfig + "\n[[image]]\nmax_edge_px = 1000\n",
			baseConfig + "\n[subagent.nested]\ntimeout_ms = 60000\n",
			baseConfig + "\nimage.max_edge_px = 1000\n",
		} {
			kimiHome, stateDir := nativeHome(t)
			writeConfig(t, kimiHome, bad)
			cfg, _ := NewKernelTuningConfig(stateDir, kimiHome)
			if st := cfg.State(); st.State != NativeStateConflict || st.Reason != "unsupported_layout" {
				t.Fatalf("bad %q -> %+v", bad, st)
			}
		}
	})
}

func TestKernelTuningTableLayoutPreservesExistingSectionAndRestoresOriginal(t *testing.T) {
	kimiHome, stateDir := nativeHome(t)
	original := baseConfig + "\n[image]\nread_byte_budget = 262144\n"
	writeConfig(t, kimiHome, original)

	first, _ := NewKernelTuningConfig(stateDir, kimiHome)
	px := 1280
	tmo := int64(1800000)
	applied := first.Update(KernelTuningPolicy{
		ImageMode:         KernelTuningModeCustom,
		ImageMaxEdgePx:    &px,
		SubagentMode:      KernelTuningModeCustom,
		SubagentTimeoutMs: &tmo,
	})
	if applied.State != NativeStateFileApplied || applied.Layout != "table" {
		t.Fatalf("table apply = %+v", applied)
	}
	text := readConfig(t, kimiHome)
	if strings.Count(text, "[image]") != 1 {
		t.Fatalf("duplicate [image] header:\n%s", text)
	}
	if !strings.Contains(text, "read_byte_budget = 262144") ||
		!strings.Contains(text, "max_edge_px = 1280") ||
		!strings.Contains(text, "[subagent]\ntimeout_ms = 1800000") {
		t.Fatalf("unexpected table config:\n%s", text)
	}

	// Simulate an existing user value tracked by receipt Original and confirm restore puts it back.
	second, _ := NewKernelTuningConfig(stateDir, kimiHome)
	if st := second.State(); st.State != NativeStateFileApplied || st.Layout != "table" {
		t.Fatalf("table restart state = %+v", st)
	}
	restored := second.Update(KernelTuningPolicy{ImageMode: KernelTuningModeInherit, SubagentMode: KernelTuningModeInherit})
	if restored.State != NativeStateRestored {
		t.Fatalf("table restore = %+v", restored)
	}
	if got := readConfig(t, kimiHome); got != original {
		t.Fatalf("table not restored:\n%q\nwant:\n%q", got, original)
	}

	// Verify Original line restoration when a receipt recorded a pre-existing key line.
	withExisting := baseConfig + "\n[image]\nmax_edge_px = 1500\n"
	writeConfig(t, kimiHome, withExisting)
	receiptObj := kernelTuningReceiptFile{
		SchemaVersion: 1,
		OwnerID:       "00000000-0000-4000-8000-000000000001",
		KimiDir:       first.HomeDir(),
		ConfigPath:    filepath.Join(first.HomeDir(), "config.toml"),
		Layout:        "table",
		Values:        map[string]string{kernelTuningFieldImage: "1500"},
		Written:       map[string]string{kernelTuningFieldImage: "1500"},
		Original:      map[string]string{kernelTuningFieldImage: "max_edge_px = 2000 # original"},
	}
	rawReceipt, _ := json.Marshal(receiptObj)
	if err := os.WriteFile(filepath.Join(stateDir, kernelTuningReceipt), rawReceipt, 0o600); err != nil {
		t.Fatal(err)
	}
	third, _ := NewKernelTuningConfig(stateDir, kimiHome)
	if st := third.Update(KernelTuningPolicy{ImageMode: KernelTuningModeInherit}); st.State != NativeStateRestored {
		t.Fatalf("original restore = %+v", st)
	}
	wantRestored := baseConfig + "\n[image]\nmax_edge_px = 2000 # original\n"
	if got := readConfig(t, kimiHome); got != wantRestored {
		t.Fatalf("original value not restored:\n%q\nwant:\n%q", got, wantRestored)
	}
}

func TestKernelTuningCoexistsWithContextPolicyAndSecondaryModel(t *testing.T) {
	kimiHome, stateDir := nativeHome(t)
	writeConfig(t, kimiHome, baseConfig)

	subagentCfg, err := NewSubagentConfig(stateDir, kimiHome)
	if err != nil {
		t.Fatal(err)
	}
	contextCfg, err := NewContextPolicyConfig(stateDir, kimiHome)
	if err != nil {
		t.Fatal(err)
	}
	tuningCfg, err := NewKernelTuningConfig(stateDir, kimiHome)
	if err != nil {
		t.Fatal(err)
	}

	if st := subagentCfg.Update(SubagentPolicy{Mode: SubagentModeForce, ModelAlias: "byok-kth-kimi/kimi-a"}, SubagentCapabilities{}); st.State != NativeStateFileApplied {
		t.Fatalf("subagent apply = %+v", st)
	}
	ratio := 0.80
	if st := contextCfg.Update(ContextPolicy{Mode: contextModeCustom, TriggerRatio: &ratio}); st.State != NativeStateFileApplied {
		t.Fatalf("context apply = %+v", st)
	}
	px := 1600
	tmo := int64(5400000)
	if st := tuningCfg.Update(KernelTuningPolicy{
		ImageMode:         KernelTuningModeCustom,
		ImageMaxEdgePx:    &px,
		SubagentMode:      KernelTuningModeCustom,
		SubagentTimeoutMs: &tmo,
	}); st.State != NativeStateFileApplied {
		t.Fatalf("tuning apply = %+v", st)
	}

	// All three modules read back clean, non-conflicting applied states.
	if st := subagentCfg.Inspect(); st.State != NativeStateFileApplied {
		t.Fatalf("subagent inspect after coexistence = %+v", st)
	}
	if st := contextCfg.State(); st.State != NativeStateFileApplied {
		t.Fatalf("context state after coexistence = %+v", st)
	}
	if st := tuningCfg.State(); st.State != NativeStateFileApplied {
		t.Fatalf("tuning state after coexistence = %+v", st)
	}

	// Release all three in any order: config.toml returns byte-for-byte to baseConfig.
	if st := tuningCfg.Update(KernelTuningPolicy{}); st.State != NativeStateRestored {
		t.Fatalf("tuning release = %+v", st)
	}
	if st := contextCfg.Update(ContextPolicy{Mode: contextModeInherit}); st.State != NativeStateRestored {
		t.Fatalf("context release = %+v", st)
	}
	if st := subagentCfg.Update(SubagentPolicy{Mode: SubagentModeInherit}, SubagentCapabilities{}); st.State != NativeStateInherit {
		t.Fatalf("subagent release = %+v", st)
	}
	if got := readConfig(t, kimiHome); got != baseConfig {
		t.Fatalf("coexistence restore mismatch:\n%q\nwant:\n%q", got, baseConfig)
	}
}
