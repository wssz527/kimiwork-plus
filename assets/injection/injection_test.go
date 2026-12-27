package injection

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func TestTranslationRendererIsEmbeddedAndUnmodified(t *testing.T) {
	data, asset, err := TranslationRenderer()
	if err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 {
		t.Fatal("empty payload")
	}
	// The digest must describe the bytes that are actually injected. A mismatch
	// means the descriptor and the payload drifted apart.
	digest := sha256.Sum256(data)
	if asset.SHA256 != hex.EncodeToString(digest[:]) {
		t.Fatalf("digest mismatch: %s", asset.SHA256)
	}
	if asset.Bytes != len(data) {
		t.Fatalf("size mismatch: %d != %d", asset.Bytes, len(data))
	}
	if asset.Version != rendererVersion {
		t.Fatalf("version %d", asset.Version)
	}
}

func TestPayloadDeclaresTheHostProtocol(t *testing.T) {
	data, _, err := TranslationRenderer()
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, marker := range requiredMarkers {
		if !contains(text, marker) {
			t.Fatalf("payload does not declare %s", marker)
		}
	}
}

func TestPayloadNeverReadsSecretsFromTheHost(t *testing.T) {
	data, _, err := TranslationRenderer()
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	// The renderer runs in the official page. It must not be handed a key, and
	// it must not have a path to the credential store.
	for _, forbidden := range []string{"apiKey", "safeStorage", "require(", "process.env"} {
		if contains(text, forbidden) {
			t.Fatalf("payload references %q", forbidden)
		}
	}
}

func TestDescribeListsEveryAsset(t *testing.T) {
	assets, err := Describe()
	if err != nil {
		t.Fatal(err)
	}
	if len(assets) != 3 || assets[0].Name != predictionFile || assets[1].Name != sidebarMenuFile || assets[2].Name != rendererFile {
		t.Fatalf("unexpected assets: %+v", assets)
	}
}

func TestPredictionRendererAndOverride(t *testing.T) {
	embedded, meta, err := PredictionRenderer()
	if err != nil || meta != describeAsset(predictionFile, predictionVersion, embedded) {
		t.Fatalf("embedded prediction = %+v, %v", meta, err)
	}
	t.Cleanup(func() { SetPredictionRendererOverride(nil) })
	patched := []byte(strings.Join(predictionRequiredMarkers, ";"))
	SetPredictionRendererOverride(func() ([]byte, bool) { return patched, true })
	data, asset, err := PredictionRenderer()
	if err != nil || string(data) != string(patched) || asset != describeAsset(predictionFile, predictionVersion, patched) {
		t.Fatalf("prediction override = %+v, %v", asset, err)
	}
	for _, missing := range predictionRequiredMarkers {
		broken := []byte(strings.ReplaceAll(string(patched), missing, missing+"Invalid"))
		SetPredictionRendererOverride(func() ([]byte, bool) { return broken, true })
		data, asset, err := PredictionRenderer()
		if err != nil || string(data) != string(embedded) || asset != meta {
			t.Fatalf("missing %s did not fall back: %+v, %v", missing, asset, err)
		}
	}
}

func TestSidebarMenuRendererIsEmbeddedAndUnmodified(t *testing.T) {
	data, asset, err := SidebarMenuRenderer()
	if err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 {
		t.Fatal("empty sidebar payload")
	}
	digest := sha256.Sum256(data)
	if asset.SHA256 != hex.EncodeToString(digest[:]) {
		t.Fatalf("digest mismatch: %s", asset.SHA256)
	}
	if asset.Bytes != len(data) {
		t.Fatalf("size mismatch: %d != %d", asset.Bytes, len(data))
	}
	if asset.Version != sidebarMenuVersion {
		t.Fatalf("version %d", asset.Version)
	}
	text := string(data)
	for _, marker := range sidebarRequiredMarkers {
		if !contains(text, marker) {
			t.Fatalf("sidebar payload does not declare %s", marker)
		}
	}
	for _, forbidden := range []string{"apiKey", "safeStorage", "require(", "process.env"} {
		if contains(text, forbidden) {
			t.Fatalf("sidebar payload references %q", forbidden)
		}
	}
}

func TestSidebarMenuRendererOverrideAndFallback(t *testing.T) {
	embedded, metadata, err := SidebarMenuRenderer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { SetSidebarMenuRendererOverride(nil) })
	patched := []byte(strings.Join(sidebarRequiredMarkers, ";\n"))
	SetSidebarMenuRendererOverride(func() ([]byte, bool) { return patched, true })
	data, asset, err := SidebarMenuRenderer()
	digest := sha256.Sum256(patched)
	if err != nil || string(data) != string(patched) || asset.SHA256 != hex.EncodeToString(digest[:]) || asset.Bytes != len(patched) {
		t.Fatalf("override = %q, %+v, %v", data, asset, err)
	}
	for _, missing := range sidebarRequiredMarkers {
		broken := []byte(strings.ReplaceAll(string(patched), missing+";\n", ""))
		if missing == sidebarRequiredMarkers[len(sidebarRequiredMarkers)-1] {
			broken = []byte(strings.TrimSuffix(string(patched), missing))
		}
		SetSidebarMenuRendererOverride(func() ([]byte, bool) { return broken, true })
		data, asset, err = SidebarMenuRenderer()
		if err != nil || string(data) != string(embedded) || asset != metadata {
			t.Fatalf("override missing %s did not fall back: %+v, %v", missing, asset, err)
		}
	}
}

func contains(haystack, needle string) bool {
	for at := 0; at+len(needle) <= len(haystack); at++ {
		if haystack[at:at+len(needle)] == needle {
			return true
		}
	}
	return false
}

func TestTranslationRendererOverrideAndFallback(t *testing.T) {
	embedded, metadata, err := TranslationRenderer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { SetTranslationRendererOverride(nil) })
	patched := []byte(strings.Join(requiredMarkers, ";\n"))
	SetTranslationRendererOverride(func() ([]byte, bool) { return patched, true })
	data, asset, err := TranslationRenderer()
	digest := sha256.Sum256(patched)
	if err != nil || string(data) != string(patched) || asset.SHA256 != hex.EncodeToString(digest[:]) || asset.Bytes != len(patched) {
		t.Fatalf("override = %q, %+v, %v", data, asset, err)
	}
	for _, missing := range requiredMarkers {
		broken := []byte(strings.ReplaceAll(string(patched), missing+";\n", ""))
		if missing == requiredMarkers[len(requiredMarkers)-1] {
			broken = []byte(strings.TrimSuffix(string(patched), missing))
		}
		SetTranslationRendererOverride(func() ([]byte, bool) { return broken, true })
		data, asset, err = TranslationRenderer()
		if err != nil || string(data) != string(embedded) || asset != metadata {
			t.Fatalf("override missing %s did not fall back: %+v, %v", missing, asset, err)
		}
	}
}
