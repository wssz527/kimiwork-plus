package bridge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/core"
)

const stateMaxAge = 5 * time.Second

type stateSnapshot struct {
	version uint64
	etag    string
	body    []byte
	epoch   uint64
	builtAt time.Time
	config  os.FileInfo
}

type stateHub struct {
	epoch   atomic.Uint64
	current atomic.Pointer[stateSnapshot]
	build   sync.Mutex
	config  configSnapshotCache
}

func sameFileVersion(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) && a.Mode() == b.Mode()
}

type configSnapshotCache struct {
	mu   sync.Mutex
	info os.FileInfo
	doc  core.Document
	rev  string
}

func (s *Service) configInfo() os.FileInfo {
	if s.StateDir == "" {
		return nil
	}
	info, _ := os.Lstat(filepath.Join(s.StateDir, "gateway.json"))
	return info
}

func (s *Service) configSnapshot(info os.FileInfo) (core.Document, string, error) {
	if info == nil {
		return s.Store.Read()
	}
	cache := &s.stateHub.config
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.doc != nil && sameFileVersion(cache.info, info) {
		return cache.doc, cache.rev, nil
	}
	doc, rev, err := s.Store.Read()
	if err == nil {
		cache.info, cache.doc, cache.rev = info, doc, rev
	}
	return doc, rev, err
}

func (s *Service) stateSnapshot(ctx context.Context) (*stateSnapshot, error) {
	h := &s.stateHub
	config := s.configInfo()
	valid := func(snapshot *stateSnapshot, info os.FileInfo) bool {
		return snapshot != nil && snapshot.epoch == h.epoch.Load() && time.Since(snapshot.builtAt) < stateMaxAge &&
			(s.StateDir == "" || sameFileVersion(snapshot.config, info))
	}
	if snap := h.current.Load(); valid(snap, config) {
		return snap, nil
	}
	h.build.Lock()
	defer h.build.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	config = s.configInfo()
	previous := h.current.Load()
	if valid(previous, config) {
		return previous, nil
	}
	epoch := h.epoch.Load()
	configDoc, rev, err := s.configSnapshot(config)
	if err != nil {
		return nil, err
	}
	doc, err := s.stateWithDoc(configDoc, rev)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	body = append(body, '\n')
	etag := hashETag("s", body)
	snap := &stateSnapshot{version: 1, etag: etag, body: body, epoch: epoch, builtAt: time.Now(), config: config}
	if previous != nil {
		snap.version = previous.version
		if etag != previous.etag {
			snap.version++
		} else {
			snap.body = previous.body
		}
	}
	h.current.Store(snap)
	return snap, nil
}

func hashETag(prefix string, body []byte) string {
	sum := sha256.Sum256(body)
	return `"` + prefix + "-" + hex.EncodeToString(sum[:8]) + `"`
}

func matchesETag(values []string, etag string) bool {
	if len(values) == 1 && strings.Trim(values[0], " \t") == "*" {
		return true
	}
	matched := false
	for _, value := range values {
		for value = strings.TrimLeft(value, " \t,"); value != ""; value = strings.TrimLeft(value[1:], " \t,") {
			value = strings.TrimPrefix(value, "W/")
			if len(value) < 2 || value[0] != '"' {
				return false
			}
			end := strings.IndexByte(value[1:], '"') + 1
			if end == 0 {
				return false
			}
			for i := 1; i < end; i++ {
				if ch := value[i]; ch < 0x21 || ch == 0x7f {
					return false
				}
			}
			matched = matched || value[:end+1] == etag
			value = strings.TrimLeft(value[end+1:], " \t")
			if value == "" {
				break
			}
			if value[0] != ',' {
				return false
			}
		}
	}
	return matched
}

func (s *Service) serveState(w http.ResponseWriter, r *http.Request) {
	snap, err := s.stateSnapshot(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("ETag", snap.etag)
	w.Header().Set("X-State-Version", strconv.FormatUint(snap.version, 10))
	if matchesETag(r.Header.Values("If-None-Match"), snap.etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(snap.body)
}
