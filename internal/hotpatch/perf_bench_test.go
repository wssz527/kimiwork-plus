package hotpatch

import "testing"

func BenchmarkHotpatchOverlay_ReadFrontend(b *testing.B) {
	const name = "assets/index.js"
	const size = 128 << 10
	manager := &Manager{active: &installedBundle{files: map[string][]byte{"frontend/" + name: make([]byte, size)}}}
	b.ReportAllocs()
	b.SetBytes(size)
	for b.Loop() {
		if body, ok := manager.ReadFrontend(name); !ok || len(body) != size {
			b.Fatal("missing test resource")
		}
	}
}
