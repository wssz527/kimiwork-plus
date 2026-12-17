package extbridge

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/wssz527/kimiwork-plus/internal/core"
)

func TestClassifyPACURLSeparatesSelfSiblingAndThirdParty(t *testing.T) {
	// 1. Canonical KimiWork + path.
	cls := ClassifyPACURL("http://127.0.0.1:28766/kwp-extbridge.pac", 28766, nil)
	if cls.Kind != PACOwnerSelf || !cls.MatchesOwnPort || !IsOurPACURL("http://127.0.0.1:28766/kwp-extbridge.pac", 28766) {
		t.Fatalf("expected self canonical PAC, got %+v", cls)
	}

	// 2. KimiCode+ canonical path must NEVER be misclassified as self or third-party!
	cls = ClassifyPACURL("http://127.0.0.1:28767/kcp-extbridge.pac", 28766, nil)
	if cls.Kind != PACOwnerSibling || cls.Sibling == nil || cls.Sibling.AppID != SiblingKimiCodeAppID || cls.Sibling.AppName != SiblingKimiCodeAppName {
		t.Fatalf("expected KimiCode+ sibling, got %+v", cls)
	}
	if IsOurPACURL("http://127.0.0.1:28767/kcp-extbridge.pac", 0) {
		t.Fatal("IsOurPACURL must never match KimiCode+ PAC URL")
	}

	// 3. Legacy /extbridge.pac belongs to self unless shared lease attributes that port to a sibling.
	cls = ClassifyPACURL("http://127.0.0.1:28766/extbridge.pac", 28766, nil)
	if cls.Kind != PACOwnerSelf || !cls.MatchesOwnPort {
		t.Fatalf("expected legacy self PAC, got %+v", cls)
	}
	siblingLease := &SharedLease{
		SchemaVersion: 1,
		Owner: &LeaseOwner{
			AppID:   SiblingKimiCodeAppID,
			AppName: SiblingKimiCodeAppName,
			Port:    28767,
			PACURL:  "http://127.0.0.1:28767/extbridge.pac",
		},
	}
	cls = ClassifyPACURL("http://127.0.0.1:28767/extbridge.pac", 28766, siblingLease)
	if cls.Kind != PACOwnerSibling || cls.Sibling == nil || cls.Sibling.AppID != SiblingKimiCodeAppID {
		t.Fatalf("expected sibling match via shared lease, got %+v", cls)
	}

	// 4. Genuine third-party PAC stays third_party.
	cls = ClassifyPACURL("http://127.0.0.1:7890/clash.pac", 28766, nil)
	if cls.Kind != PACOwnerThirdParty {
		t.Fatalf("expected third_party, got %+v", cls)
	}
}

func TestSiblingCoexistenceYieldHandoverAndNoDelete(t *testing.T) {
	port := pickFreePort(t)
	leasePath := filepath.Join(t.TempDir(), "extbridge-lease.json")
	kcpPAC := "http://127.0.0.1:28767/kcp-extbridge.pac"

	// Pre-seed shared lease as if KimiCode+ already owns browser extension takeover
	// and originally backed up user's corporate proxy.
	if err := WriteSharedLease(leasePath, SharedLease{
		SchemaVersion: 1,
		Owner: &LeaseOwner{
			AppID:       SiblingKimiCodeAppID,
			AppName:     SiblingKimiCodeAppName,
			Port:        28767,
			PACURL:      kcpPAC,
			ModelPrefix: "kcp/",
		},
		OriginalProxy: &SharedOriginalProxy{
			CapturedBy:     SiblingKimiCodeAppID,
			WinHadURL:      true,
			WinPreviousURL: "http://corp.example/original.pac",
		},
	}); err != nil {
		t.Fatal(err)
	}

	var (
		mu           sync.Mutex
		livePAC      = kcpPAC
		applyCalls   atomic.Int32
		restoreCalls atomic.Int32
		silent       = true
	)
	mgr := NewManager(Options{
		StateDir:        t.TempDir(),
		SharedLeasePath: leasePath,
		SilentSysProxy:  &silent,
		VerifyTrust: func(context.Context, string, []byte, string) (bool, error) {
			return true, nil
		},
		ProbeSiblingAlive: func(context.Context, string, int) bool { return true },
		InspectSysProxy: func(context.Context, int) SystemProxyStatus {
			mu.Lock()
			u := livePAC
			mu.Unlock()
			return SystemProxyStatus{
				Supported:     true,
				ConfiguredURL: u,
			}
		},
		ApplySysProxy: func(_ context.Context, _ string, pacURL string) error {
			applyCalls.Add(1)
			mu.Lock()
			livePAC = pacURL
			mu.Unlock()
			return nil
		},
		RestoreSysProxy: func(_ context.Context, _ string, _ int) error {
			restoreCalls.Add(1)
			mu.Lock()
			livePAC = ""
			mu.Unlock()
			return nil
		},
	})
	defer func() { _ = mgr.Close() }()

	cfg := core.DefaultExtBridgeSettings()
	cfg.Enabled = true
	cfg.Port = port
	cfg.AutoSystemProxy = true
	if err := mgr.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}

	// 1. Status detects KimiCode+ cleanly as SiblingOwner (NOT ConflictPAC!).
	st := mgr.Status(context.Background())
	if st.SystemProxy.ConflictPAC || st.SystemProxy.Active {
		t.Fatalf("expected sibling yield, not conflict/active: %+v", st.SystemProxy)
	}
	if st.SystemProxy.SiblingOwner == nil || st.SystemProxy.SiblingOwner.AppID != SiblingKimiCodeAppID || !st.SystemProxy.SiblingOwner.Alive {
		t.Fatalf("expected alive KimiCode+ sibling owner, got %+v", st.SystemProxy.SiblingOwner)
	}

	// 2. Background SyncSilentSystemProxy MUST yield peacefully (0 apply, 0 restore!).
	mgr.SyncSilentSystemProxy(context.Background())
	if applyCalls.Load() != 0 || restoreCalls.Load() != 0 {
		t.Fatalf("silent sync must yield to active sibling: apply=%d restore=%d", applyCalls.Load(), restoreCalls.Load())
	}

	// 3. Disabling KimiWork + while KimiCode+ owns PAC MUST NOT delete KimiCode+'s PAC or lease!
	offCfg := cfg
	offCfg.Enabled = false
	if _, err := mgr.OneClickTakeover(context.Background(), offCfg); err != nil {
		t.Fatalf("disable while sibling owns failed: %v", err)
	}
	if restoreCalls.Load() != 0 {
		t.Fatalf("must never restore sibling PAC on disable, restoreCalls=%d", restoreCalls.Load())
	}
	leaseAfterOff, ok := ReadSharedLease(leasePath)
	if !ok || leaseAfterOff.Owner == nil || leaseAfterOff.Owner.AppID != SiblingKimiCodeAppID {
		t.Fatalf("sibling lease must stay intact: %+v", leaseAfterOff)
	}

	// 4. Explicit user OneClickTakeover performs peaceful handover AND preserves KimiCode+'s OriginalProxy!
	res, err := mgr.OneClickTakeover(context.Background(), cfg)
	if err != nil || !res.OK || !res.SystemProxy.Active || res.SystemProxy.SiblingOwner != nil {
		t.Fatalf("explicit handover failed: res=%+v err=%v", res, err)
	}
	if applyCalls.Load() != 1 {
		t.Fatalf("expected 1 apply call on explicit handover, got %d", applyCalls.Load())
	}
	mu.Lock()
	gotPAC := livePAC
	mu.Unlock()
	if !strings.HasSuffix(gotPAC, CanonicalPACPath) {
		t.Fatalf("expected canonical %s, got %q", CanonicalPACPath, gotPAC)
	}
	leaseAfterHandover, ok := ReadSharedLease(leasePath)
	if !ok || leaseAfterHandover.Owner == nil || leaseAfterHandover.Owner.AppID != AppID {
		t.Fatalf("expected KimiWork + lease owner after handover, got %+v", leaseAfterHandover)
	}
	if leaseAfterHandover.OriginalProxy == nil || leaseAfterHandover.OriginalProxy.WinPreviousURL != "http://corp.example/original.pac" {
		t.Fatalf("originalProxy must be preserved across handover, got %+v", leaseAfterHandover.OriginalProxy)
	}

	// 5. Canonical /kwp-extbridge.pac and legacy /extbridge.pac both serve PAC, and /health exposes appId.
	for _, p := range []string{CanonicalPACPath, LegacyPACPath} {
		resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d%s", port, p))
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s failed: resp=%v err=%v", p, resp, err)
		}
		_ = resp.Body.Close()
	}
	healthResp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/health", port))
	if err != nil || healthResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /health failed: %v", err)
	}
	_ = healthResp.Body.Close()

	// 6. Simulate KimiCode+ later taking back PAC before KimiWork + closes -> Close() must NOT restore KimiCode+'s PAC!
	mu.Lock()
	livePAC = kcpPAC
	mu.Unlock()
	mgr.invalidateSysProxyCache()
	if err := mgr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if restoreCalls.Load() != 0 {
		t.Fatalf("Close must never delete sibling PAC, restoreCalls=%d", restoreCalls.Load())
	}
}
