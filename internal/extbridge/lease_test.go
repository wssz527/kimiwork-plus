package extbridge

import (
	"context"
	"path/filepath"
	"testing"
)

func TestClassifyPACURLFourWay(t *testing.T) {
	kcp := KimiCodeProfile()
	kwp := KimiWorkProfile()
	lease := &SharedLease{
		SchemaVersion: LeaseSchemaVersion,
		Owner: &LeaseOwner{
			AppID:   kwp.AppID,
			AppName: kwp.AppName,
			Port:    kwp.DefaultPort,
			PACURL:  "http://127.0.0.1:28766/kwp-extbridge.pac",
		},
	}

	if got := kcp.ClassifyPACURL("", 28767, lease); got.Kind != PACOwnerNone {
		t.Fatalf("empty URL kind = %q, want none", got.Kind)
	}

	self := kcp.ClassifyPACURL("http://127.0.0.1:28767/kcp-extbridge.pac", 28767, lease)
	if self.Kind != PACOwnerSelf || !self.MatchesOwnPort || self.Port != 28767 {
		t.Fatalf("self classification = %+v", self)
	}

	selfWrongPort := kcp.ClassifyPACURL("http://127.0.0.1:29999/kcp-extbridge.pac", 28767, lease)
	if selfWrongPort.Kind != PACOwnerSelf || selfWrongPort.MatchesOwnPort {
		t.Fatalf("self wrong port classification = %+v", selfWrongPort)
	}

	sibKWP := kcp.ClassifyPACURL("http://127.0.0.1:28766/kwp-extbridge.pac", 28767, lease)
	if sibKWP.Kind != PACOwnerSibling || sibKWP.Sibling == nil || sibKWP.Sibling.AppID != kwp.AppID {
		t.Fatalf("sibling kwp classification = %+v", sibKWP)
	}

	sibLegacy := kcp.ClassifyPACURL("http://127.0.0.1:28766/extbridge.pac", 28767, lease)
	if sibLegacy.Kind != PACOwnerSibling || sibLegacy.Sibling == nil || sibLegacy.Sibling.AppID != kwp.AppID {
		t.Fatalf("sibling legacy classification = %+v", sibLegacy)
	}

	// Symmetric check from KimiWork + perspective: /kwp-extbridge.pac and legacy /extbridge.pac are self; /kcp-extbridge.pac is sibling.
	kwpSelf := kwp.ClassifyPACURL("http://127.0.0.1:28766/extbridge.pac", 28766, nil)
	if kwpSelf.Kind != PACOwnerSelf || !kwpSelf.MatchesOwnPort {
		t.Fatalf("kwp legacy self classification = %+v", kwpSelf)
	}
	kwpSib := kwp.ClassifyPACURL("http://127.0.0.1:28767/kcp-extbridge.pac", 28766, nil)
	if kwpSib.Kind != PACOwnerSibling || kwpSib.Sibling == nil || kwpSib.Sibling.AppID != kcp.AppID {
		t.Fatalf("kwp sibling kcp classification = %+v", kwpSib)
	}

	thirdParty := kcp.ClassifyPACURL("http://127.0.0.1:7890/clash.pac", 28767, lease)
	if thirdParty.Kind != PACOwnerThirdParty {
		t.Fatalf("third-party classification = %+v", thirdParty)
	}

	remoteThirdParty := kcp.ClassifyPACURL("https://corp.example.com/proxy.pac", 28767, lease)
	if remoteThirdParty.Kind != PACOwnerThirdParty {
		t.Fatalf("remote third-party classification = %+v", remoteThirdParty)
	}
}

func TestPeacefulHandoverPreservesOriginalProxyAndSiblingSafety(t *testing.T) {
	for _, tc := range []struct {
		name    string
		self    Profile
		sibling Profile
	}{
		{"kcp_takes_over_from_kwp", KimiCodeProfile(), KimiWorkProfile()},
		{"kwp_takes_over_from_kcp", KimiWorkProfile(), KimiCodeProfile()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testPeacefulHandoverForProfile(t, tc.self, tc.sibling)
		})
	}
}

func testPeacefulHandoverForProfile(t *testing.T, selfProfile, siblingProfile Profile) {
	t.Helper()
	dir := t.TempDir()
	leasePath := filepath.Join(dir, "extbridge-lease.json")
	siblingPAC := "http://127.0.0.1:" + "28766" + siblingProfile.CanonicalPACPath
	if siblingProfile.DefaultPort == 28767 {
		siblingPAC = "http://127.0.0.1:28767" + siblingProfile.CanonicalPACPath
	}

	initialLease := SharedLease{
		SchemaVersion: LeaseSchemaVersion,
		Owner: &LeaseOwner{
			AppID:       siblingProfile.AppID,
			AppName:     siblingProfile.AppName,
			Port:        siblingProfile.DefaultPort,
			PACURL:      siblingPAC,
			ModelPrefix: siblingProfile.ModelPrefix,
		},
		OriginalProxy: &SharedOriginalProxy{
			CapturedBy:     siblingProfile.AppID,
			CapturedAt:     1700000000000,
			WinHadURL:      true,
			WinPreviousURL: "https://corp.example.com/orig.pac",
		},
		Peers: []LeasePeer{},
	}
	if err := WriteSharedLease(leasePath, initialLease); err != nil {
		t.Fatalf("WriteSharedLease: %v", err)
	}

	livePAC := siblingPAC
	applyCalls := 0
	restoreCalls := 0
	silent := true

	mgr := NewManager(Options{
		Profile:         selfProfile,
		StateDir:        dir,
		SharedLeasePath: leasePath,
		SilentSysProxy:  &silent,
		VerifyTrust: func(context.Context, string, []byte, string) (bool, error) {
			return true, nil
		},
		InspectSysProxy: func(_ context.Context, _ int) SystemProxyStatus {
			return SystemProxyStatus{
				Supported:     true,
				ConfiguredURL: livePAC,
			}
		},
		ApplySysProxy: func(_ context.Context, _ string, pacURL string) error {
			applyCalls++
			livePAC = pacURL
			return nil
		},
		RestoreSysProxy: func(_ context.Context, _ string, _ int) error {
			restoreCalls++
			livePAC = ""
			return nil
		},
		ProbeSiblingAlive: func(context.Context, string, int) bool {
			return true
		},
	})
	defer mgr.Close()

	cfg := selfProfile.DefaultConfig()
	cfg.Enabled = true
	cfg.Port = pickFreePort(t)
	if err := mgr.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}

	// 1. Background SyncSilentSystemProxy MUST yield to sibling.
	mgr.SyncSilentSystemProxy(context.Background())
	if applyCalls != 0 {
		t.Fatalf("SyncSilentSystemProxy stole PAC from sibling (applyCalls=%d)", applyCalls)
	}
	st := mgr.Status(context.Background())
	if st.SystemProxy.SiblingOwner == nil || st.SystemProxy.SiblingOwner.AppID != siblingProfile.AppID || !st.SystemProxy.SiblingOwner.Alive {
		t.Fatalf("expected active sibling status, got %+v", st.SystemProxy)
	}

	// 2. Restore while sibling owns PAC must NOT touch sibling's PAC or lease.
	if _, err := mgr.RestoreSystemProxy(context.Background()); err != nil {
		t.Fatalf("RestoreSystemProxy: %v", err)
	}
	if restoreCalls != 0 || livePAC != siblingPAC {
		t.Fatalf("RestoreSystemProxy disturbed sibling PAC: calls=%d live=%q", restoreCalls, livePAC)
	}

	// 3. Explicit user OneClickTakeover performs peaceful handover and preserves originalProxy.
	res, err := mgr.OneClickTakeover(context.Background(), cfg)
	if err != nil || !res.OK {
		t.Fatalf("OneClickTakeover failed: res=%+v err=%v", res, err)
	}
	if applyCalls != 1 || !selfProfile.IsOurPACURL(livePAC, cfg.Port) {
		t.Fatalf("expected takeover to switch PAC to self: applyCalls=%d live=%q", applyCalls, livePAC)
	}
	afterHandover, ok := ReadSharedLease(leasePath)
	if !ok || afterHandover.Owner == nil || afterHandover.Owner.AppID != selfProfile.AppID || afterHandover.Owner.ModelPrefix != selfProfile.ModelPrefix {
		t.Fatalf("unexpected lease owner after handover: %+v", afterHandover)
	}
	if afterHandover.OriginalProxy == nil || afterHandover.OriginalProxy.WinPreviousURL != "https://corp.example.com/orig.pac" {
		t.Fatalf("originalProxy was lost during peaceful handover: %+v", afterHandover.OriginalProxy)
	}

	// 4. Explicit disable when self owns PAC restores and clears lease cleanly.
	cfg.Enabled = false
	if _, err := mgr.OneClickTakeover(context.Background(), cfg); err != nil {
		t.Fatalf("disable OneClickTakeover: %v", err)
	}
	if restoreCalls != 1 || livePAC != "" {
		t.Fatalf("expected disable to restore self PAC: restoreCalls=%d live=%q", restoreCalls, livePAC)
	}
	if _, exists := ReadSharedLease(leasePath); exists {
		t.Fatalf("expected shared lease file to be removed after clean self restore")
	}
}
