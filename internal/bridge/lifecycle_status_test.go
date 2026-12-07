package bridge

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/platform"
)

type statusOnlyManager struct {
	platform.Manager
	state platform.ManagerState
}

func (m statusOnlyManager) Status(context.Context) (platform.ManagerState, error) {
	return m.state, nil
}

func TestStateReadsServiceRegistration(t *testing.T) {
	previous := openServiceManager
	openServiceManager = func(platform.ManagerOptions) (platform.Manager, error) {
		return statusOnlyManager{state: platform.ManagerState{Registered: true, Enabled: true, Kind: "launchd"}}, nil
	}
	t.Cleanup(func() { openServiceManager = previous })
	store, err := core.Open(t.TempDir() + "/state")
	if err != nil {
		t.Fatal(err)
	}
	service := Service{Store: store, StateDir: t.TempDir()}
	state, err := service.State()
	if err != nil {
		t.Fatal(err)
	}
	actual := core.Object(state["service"])
	if actual["registered"] != true || actual["loginStartup"] != "enabled" || actual["serviceKind"] != "launchd" {
		t.Fatalf("stale service state: %+v", actual)
	}
}

type blockingStatusManager struct {
	platform.Manager
	calls       *atomic.Int32
	firstEnter  chan struct{}
	firstUnblock chan struct{}
	enabled     *atomic.Bool
}

func (m blockingStatusManager) Status(context.Context) (platform.ManagerState, error) {
	n := m.calls.Add(1)
	if n == 2 {
		close(m.firstEnter)
		<-m.firstUnblock
	}
	return platform.ManagerState{Registered: true, Enabled: m.enabled.Load(), Kind: "launchd"}, nil
}

func TestServiceStatusConcurrentInvalidationRetriggersRefreshAndSSE(t *testing.T) {
	var calls atomic.Int32
	var enabled atomic.Bool
	firstEnter := make(chan struct{})
	firstUnblock := make(chan struct{})

	prevMgr := openServiceManager
	openServiceManager = func(platform.ManagerOptions) (platform.Manager, error) {
		return blockingStatusManager{calls: &calls, firstEnter: firstEnter, firstUnblock: firstUnblock, enabled: &enabled}, nil
	}
	t.Cleanup(func() { openServiceManager = prevMgr })

	store, err := core.Open(t.TempDir() + "/state")
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{Store: store, StateDir: t.TempDir(), serviceStatusTTL: time.Millisecond}
	t.Cleanup(func() { _ = service.Close(context.Background()) })

	ch, _, ok := service.events.subscribe(service)
	if !ok {
		t.Fatal("failed to subscribe to events")
	}
	defer service.events.unsubscribe(ch)

	// 1. Cold probe caches enabled=false (call #1).
	if doc := service.serviceStatus(); doc["loginStartup"] != "manual" {
		t.Fatalf("initial loginStartup = %v, want manual", doc["loginStartup"])
	}
	time.Sleep(5 * time.Millisecond)

	// 2. Stale read kicks off async refresh (call #2) which blocks on firstUnblock.
	_ = service.serviceStatus()
	select {
	case <-firstEnter:
	case <-time.After(2 * time.Second):
		t.Fatal("background probe did not start")
	}

	// 3. Concurrent invalidation arrives while call #2 is still in flight.
	enabled.Store(true)
	service.invalidateServiceStatus()
	close(firstUnblock)

	// 4. The worker must loop for the newer generation (call #3), update cache, and push SSE "service".
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev := <-ch:
			for _, topic := range ev.Topics {
				if topic == "service" {
					if got := service.serviceStatus()["loginStartup"]; got != "enabled" {
						t.Fatalf("after service SSE, loginStartup = %v, want enabled", got)
					}
					if calls.Load() < 3 {
						t.Fatalf("expected follow-up probe (>=3 calls), got %d", calls.Load())
					}
					return
				}
			}
		case <-deadline:
			t.Fatalf("timed out waiting for service SSE after concurrent invalidation (calls=%d, loginStartup=%v)",
				calls.Load(), service.serviceStatus()["loginStartup"])
		}
	}
}
