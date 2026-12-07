package byokdns

import "testing"

func BenchmarkByokDNSReply(b *testing.B) {
	for _, tc := range []struct {
		name, domain string
		qtype        byte
	}{
		{"A", "\x03dev\x03msh\x04team", 1},
		{"AAAA", "\x03dev\x03msh\x04team", 28},
		{"Unknown", "\x05other\x03msh\x04team", 1},
	} {
		b.Run(tc.name, func(b *testing.B) {
			packet := append([]byte{0, 7, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0}, tc.domain...)
			packet = append(packet, 0, 0, tc.qtype, 0, 1)
			b.ReportAllocs()
			for b.Loop() {
				if Reply(packet) == nil {
					b.Fatal("missing DNS response")
				}
			}
		})
	}
}
