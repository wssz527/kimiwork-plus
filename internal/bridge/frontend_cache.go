package bridge

import (
	"log"
	"mime"
	"path/filepath"
	"slices"
	"sync"

	"github.com/wssz527/kimiwork-plus/frontend"
)

type frontendAsset struct {
	body        []byte
	etag        string
	contentType string
}

type frontendCache struct {
	mu      sync.Mutex
	version string
	assets  map[string]frontendAsset
}

func (s *Service) frontendAsset(name string) (frontendAsset, bool) {
	c := &s.frontendCache
	c.mu.Lock()
	defer c.mu.Unlock()
	version := BuildID
	if s.Hotpatch != nil {
		if bundle := s.Hotpatch.Status().CurrentBundleVersion; bundle != "" {
			version = bundle
		}
	}
	if c.assets == nil || c.version != version {
		c.assets, c.version = make(map[string]frontendAsset), version
	}
	if asset, ok := c.assets[name]; ok {
		return asset, true
	}
	var body []byte
	var overlay bool
	if s.Hotpatch != nil {
		body, overlay = s.Hotpatch.ReadFrontend(name)
	}
	if !overlay {
		var err error
		body, err = frontend.Assets.ReadFile(name)
		if err != nil {
			return frontendAsset{}, false
		}
	}
	asset := frontendAsset{body: body, etag: hashETag(version, body), contentType: mime.TypeByExtension(filepath.Ext(name))}
	c.assets[name] = asset
	return asset, true
}

func (s *Service) HotpatchApplied(components []string) {
	s.frontendCache.mu.Lock()
	s.frontendCache.assets = nil
	s.frontendCache.mu.Unlock()
	if err := SyncHotpatchOverrides(s.Hotpatch); err != nil {
		log.Print(err)
		return
	}
	reload := slices.Contains(components, "frontend")
	s.invalidateState(&reload, "hotpatch")
}
