package webtools

import "testing"

func BenchmarkNormalizeServiceURL(b *testing.B) {
	for i := 0; i < b.N; i++ {
		if _, ok := NormalizeServiceURL("https://webtools.example.test/search/"); !ok {
			b.Fatal("valid URL rejected")
		}
	}
}
