package bridge

import (
	"log"
	"mime"
	"path/filepath"
	"slices"
	"sync"

	"github.com/wssz527/kimiwork-plus/frontend"
	"github.com/wssz527/kimiwork-plus/internal/hotpatch"
)

type frontendAsset struct {
	body        []byte
	etag        string
	contentType string
}

type frontendCache struct {
	mu                sync.Mutex
	version           string
	assets            map[string]frontendAsset
	publishedFrontend string
	publishedSet      bool
	failedApplyBundle string
}

func activeFrontendBundle(patches *hotpatch.Manager) string {
	if patches == nil {
		return ""
	}
	st := patches.Status()
	if st.CurrentBundleVersion != "" && slices.Contains(st.ActiveComponents, "frontend") {
		return st.CurrentBundleVersion
	}
	return ""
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
		if !c.publishedSet {
			c.publishedFrontend = activeFrontendBundle(s.Hotpatch)
			c.publishedSet = true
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
		if s.Hotpatch != nil {
			failed := s.Hotpatch.Status().CurrentBundleVersion
			s.frontendCache.mu.Lock()
			s.frontendCache.failedApplyBundle = failed
			s.frontendCache.mu.Unlock()
		}
		log.Print(err)
		return
	}
	// An injection payload that reached the override must reach the running pages
	// too: without this the managed child keeps serving the previous script until
	// it restarts, which defeats the hotpatch channel entirely.
	injectionChanged := slices.Contains(components, "injection")
	if injectionChanged && s.OnInjectionHotpatch != nil {
		s.OnInjectionHotpatch()
	}
	reload := slices.Contains(components, "frontend")
	if s.Hotpatch != nil {
		st := s.Hotpatch.Status()
		current := ""
		if st.CurrentBundleVersion != "" && slices.Contains(st.ActiveComponents, "frontend") {
			current = st.CurrentBundleVersion
		}
		s.frontendCache.mu.Lock()
		wasFailedRollback := s.frontendCache.failedApplyBundle != "" &&
			!st.CanRollback &&
			st.CurrentBundleVersion != s.frontendCache.failedApplyBundle
		s.frontendCache.failedApplyBundle = ""
		if s.frontendCache.publishedSet {
			reload = reload && current != s.frontendCache.publishedFrontend
		} else if wasFailedRollback {
			reload = false
		}
		s.frontendCache.publishedFrontend = current
		s.frontendCache.publishedSet = true
		s.frontendCache.mu.Unlock()
	}
	s.invalidateState(&reload, "hotpatch")
}
