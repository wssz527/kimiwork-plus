package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"
)

const (
	eventLimit = 16
	eventDelay = 30 * time.Millisecond
)

type stateEvent struct {
	Version  uint64   `json:"version"`
	Topics   []string `json:"topics"`
	ETag     string   `json:"etag"`
	Time     int64    `json:"ts"`
	ReloadUI *bool    `json:"reloadUI,omitempty"`
}

type eventBatch struct {
	topics   []string
	reloadUI *bool
}

type eventHub struct {
	mu          sync.Mutex
	stop        <-chan struct{}
	cancel      context.CancelFunc
	done        chan struct{}
	wake        chan struct{}
	subscribers map[chan stateEvent]struct{}
	pending     eventBatch
	closed      bool
}

func (h *eventHub) subscribe(s *Service) (chan stateEvent, <-chan struct{}, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || len(h.subscribers) >= eventLimit {
		return nil, nil, false
	}
	if h.stop == nil {
		ctx, cancel := context.WithCancel(context.Background())
		h.stop, h.cancel, h.done, h.wake = ctx.Done(), cancel, make(chan struct{}), make(chan struct{}, 1)
		h.subscribers = make(map[chan stateEvent]struct{})
		go h.run(s, ctx, h.done, h.wake)
	}
	ch := make(chan stateEvent, eventLimit)
	h.subscribers[ch] = struct{}{}
	return ch, h.stop, true
}

func (h *eventHub) unsubscribe(ch chan stateEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.subscribers, ch)
}

func (h *eventHub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.closed {
		h.closed = true
		if h.cancel != nil {
			h.cancel()
		}
	}
}

func (h *eventHub) wait(ctx context.Context) error {
	h.mu.Lock()
	done := h.done
	h.mu.Unlock()
	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func appendTopics(dst []string, topics ...string) []string {
	for _, topic := range topics {
		switch topic {
		case "config", "operation", "autosync", "autotakeover", "integration", "accounts", "usage", "updates", "hotpatch", "service", "policies", "resync", "alerts", "quota":
			if !slices.Contains(dst, topic) {
				dst = append(dst, topic)
			}
		}
	}
	return dst
}

func (s *Service) InvalidateState(topics ...string) {
	s.invalidateState(nil, topics...)
}

func (s *Service) invalidateState(reload *bool, topics ...string) {
	s.stateHub.epoch.Add(1)
	h := &s.events
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || len(h.subscribers) == 0 {
		return
	}
	h.pending.topics = appendTopics(h.pending.topics, topics...)
	if reload != nil && (h.pending.reloadUI == nil || *reload) {
		h.pending.reloadUI = reload
	}
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

func (h *eventHub) broadcast(event stateEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	for sub := range h.subscribers {
		select {
		case sub <- event:
			continue
		default:
		}
		latest := event
		clonedTopics := false
	drain:
		for {
			select {
			case old := <-sub:
				for _, topic := range old.Topics {
					if !slices.Contains(latest.Topics, topic) {
						if !clonedTopics {
							latest.Topics = slices.Clone(latest.Topics)
							clonedTopics = true
						}
						latest.Topics = append(latest.Topics, topic)
					}
				}
				if old.ReloadUI != nil && (latest.ReloadUI == nil || *old.ReloadUI) {
					latest.ReloadUI = old.ReloadUI
				}
			default:
				break drain
			}
		}
		sub <- latest
	}
}

func (h *eventHub) run(s *Service, ctx context.Context, done chan struct{}, wake <-chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(stateMaxAge)
	defer ticker.Stop()
	var timer *time.Timer
	var ready <-chan time.Time
	var sent uint64
	if current := s.stateHub.current.Load(); current != nil {
		sent = current.version
	}
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-wake:
			if ready == nil {
				if timer == nil {
					timer = time.NewTimer(eventDelay)
				} else {
					timer.Reset(eventDelay)
				}
				ready = timer.C
			}
			continue
		case <-ready:
			ready = nil
		case <-ticker.C:
			if ready != nil {
				continue
			}
		}
		h.mu.Lock()
		var batch eventBatch
		if len(h.subscribers) != 0 {
			batch, h.pending = h.pending, eventBatch{}
		} else {
			h.mu.Unlock()
			continue
		}
		h.mu.Unlock()
		snap, err := s.stateSnapshot(ctx)
		if err != nil || (snap.version <= sent && batch.reloadUI == nil) {
			continue
		}
		sent = snap.version
		if len(batch.topics) == 0 {
			batch.topics = []string{"resync"}
		}
		h.broadcast(newStateEvent(snap, batch))
	}
}

func newStateEvent(snap *stateSnapshot, batch eventBatch) stateEvent {
	return stateEvent{Version: snap.version, Topics: batch.topics, ETag: snap.etag, Time: time.Now().UnixMilli(), ReloadUI: batch.reloadUI}
}

func writeEvent(w http.ResponseWriter, kind string, version uint64, data any) error {
	body, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", version, kind, body)
	return err
}

func (s *Service) serveEvents(w http.ResponseWriter, r *http.Request) {
	if q := r.URL.Query(); q.Has("token") || q.Has("key") {
		fail(w, errors.New("unauthorized"))
		return
	}
	ch, closed, ok := s.events.subscribe(s)
	if !ok {
		fail(w, errors.New("events_limit_reached"))
		return
	}
	defer s.events.unsubscribe(ch)
	snap, err := s.stateSnapshot(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	controller := http.NewResponseController(w)
	_ = controller.SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("X-Accel-Buffering", "no")
	write := func(send func() error) bool {
		_ = controller.SetWriteDeadline(time.Now().Add(200 * time.Millisecond))
		err := send()
		if err == nil {
			err = controller.Flush()
		}
		_ = controller.SetWriteDeadline(time.Time{})
		return err == nil
	}
	if !write(func() error {
		if _, err := fmt.Fprint(w, "retry: 3000\n"); err != nil {
			return err
		}
		return writeEvent(w, "hello", snap.version, struct {
			Version uint64 `json:"version"`
			ETag    string `json:"etag"`
			BuildID string `json:"buildId"`
		}{snap.version, snap.etag, BuildID})
	}) {
		return
	}
	if last, err := strconv.ParseUint(r.Header.Get("Last-Event-ID"), 10, 64); err == nil && last != snap.version {
		if !write(func() error {
			return writeEvent(w, "state", snap.version, newStateEvent(snap, eventBatch{topics: []string{"resync"}}))
		}) {
			return
		}
	}
	seen := snap.version
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-closed:
			return
		case event := <-ch:
			if event.Version < seen || (event.Version == seen && event.ReloadUI == nil) {
				continue
			}
			seen = event.Version
			if !write(func() error { return writeEvent(w, "state", event.Version, event) }) {
				return
			}
		case <-ping.C:
			if !write(func() error { _, err := fmt.Fprint(w, ": ping\n\n"); return err }) {
				return
			}
		}
	}
}
