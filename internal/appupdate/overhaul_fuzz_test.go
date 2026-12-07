package appupdate

import (
	"cmp"
	"testing"
)

func FuzzParseReleaseSemver(f *testing.F) {
	f.Add("v1.2.3-preview.2", "v1.2.3-preview.10", "1.2.3+metadata")
	f.Add("1.0.0-999999999999999999999999", "1.0.0-a", "1.0.1")
	f.Add("v", "1.0.01", "1.2.3-")
	f.Fuzz(func(t *testing.T, first, second, third string) {
		a, okA := parseReleaseSemver(first)
		b, okB := parseReleaseSemver(second)
		c, okC := parseReleaseSemver(third)
		if okA && compareReleaseSemver(a, a) != 0 {
			t.Fatal("version is not equal to itself")
		}
		if okA && okB && cmp.Compare(compareReleaseSemver(a, b), 0) != -cmp.Compare(compareReleaseSemver(b, a), 0) {
			t.Fatal("version ordering is not antisymmetric")
		}
		if okA && okB && okC && compareReleaseSemver(a, b) <= 0 && compareReleaseSemver(b, c) <= 0 && compareReleaseSemver(a, c) > 0 {
			t.Fatal("version ordering is not transitive")
		}
	})
}
