package byokdns

import (
	"bytes"
	"context"
	"encoding/binary"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func FuzzReply(f *testing.F) {
	f.Add([]byte("\x00\x02\x01\x00\x00\x01\x00\x00\x00\x00\x00\x00\x03DEV\x03msh\x04team\x00\x00\x01\x00\x01"))
	f.Add([]byte{0, 1})
	f.Fuzz(func(t *testing.T, packet []byte) {
		response := Reply(packet)
		if response == nil {
			return
		}
		if len(response) < 17 || len(response) > len(packet)+16 || !bytes.Equal(response[:2], packet[:2]) || response[2]&0x84 != 0x84 {
			t.Fatalf("invalid response envelope: %x", response)
		}
		answers := binary.BigEndian.Uint16(response[6:8])
		if answers > 1 || answers == 1 && !bytes.Equal(response[len(response)-4:], []byte{10, 255, 255, 254}) {
			t.Fatalf("invalid address response: %x", response)
		}
	})
}

func FuzzUpdateHosts(f *testing.F) {
	f.Add([]byte("\xef\xbb\xbf127.0.0.1 localhost\r\n# retained\r"))
	f.Add([]byte(HostsMarker + "\n" + HostsEntry() + "\n"))
	f.Add([]byte{0})
	f.Fuzz(func(t *testing.T, input []byte) {
		removed, _, err := UpdateHosts(input, "remove-dns")
		if err != nil {
			return
		}
		prepared, _, err := UpdateHosts(input, "prepare")
		if err != nil {
			t.Fatal(err)
		}
		if again, changed, err := UpdateHosts(prepared, "prepare"); err != nil || changed || !bytes.Equal(again, prepared) {
			t.Fatal("prepare must be idempotent")
		}
		if restored, _, err := UpdateHosts(prepared, "remove-dns"); err != nil || !bytes.Equal(restored, removed) {
			t.Fatal("prepare/remove changed unrelated hosts bytes")
		}
	})
}

func TestProbeInvalidateConcurrentRace(t *testing.T) {
	for range 20 {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		started, release := make(chan struct{}), make(chan struct{})
		var calls atomic.Int32
		p := &Probe{Lookup: func(context.Context, string) (string, error) {
			if calls.Add(1) == 1 {
				close(started)
				<-release
				return "8.8.8.8", nil
			}
			return "10.9.8.7", nil
		}}
		var workers sync.WaitGroup
		for range 16 {
			workers.Go(func() {
				if result := p.DNS(ctx); !result.Passed || result.Address != "10.9.8.7" {
					t.Errorf("stale caller result: %+v", result)
				}
			})
		}
		select {
		case <-started:
		case <-ctx.Done():
			close(release)
			workers.Wait()
			cancel()
			t.Fatal("initial DNS lookup never began")
		}
		p.Invalidate()
		close(release)
		workers.Wait()
		cancel()
		if calls.Load() != 2 {
			t.Fatalf("expected one lookup per generation, got %d", calls.Load())
		}
	}
}
