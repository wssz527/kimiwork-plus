//go:build darwin

package appupdate

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func FuzzMatchingBinaryPIDs(f *testing.F) {
	f.Add("Kimi Work+", "Kimi Work")
	f.Add("Kimi  Work [preview](beta)", "Kimi Work [preview](beta)")
	f.Fuzz(func(t *testing.T, app, other string) {
		if app == other || strings.ContainsAny(app+other, "/\x00\r\n\t") {
			return
		}
		const binary = "Contents/MacOS/KimiWorkPlus"
		target := filepath.Join("/Applications", app+".app", binary)
		foreign := filepath.Join("/Applications", other+".app", binary)
		if target == foreign {
			return
		}
		ps := " 31\t" + target + "\n 32 " + foreign + "\n 33 " + target + " --flag\n 34 " + target + "-similar\n"
		if got := matchingBinaryPIDs(ps, target, 33); !slices.Equal(got, []int{31}) {
			t.Fatalf("non-literal process match: %v", got)
		}
	})
}
