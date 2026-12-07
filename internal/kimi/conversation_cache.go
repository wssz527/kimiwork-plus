package kimi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

type conversationRevision struct {
	home, profile, stateDir, mode, catalog, path, executable, nodeOverride string
	files                                                                  [7]fileStamp
}

func (s conversationStore) databasePath() string {
	return filepath.Join(s.home, "agents", "main", "sessions", "hosted-logical", "conversations.sqlite")
}

func (s conversationStore) revision() (conversationRevision, bool) {
	database := s.databasePath()
	revision := conversationRevision{home: s.home, profile: s.profile, stateDir: s.stateDir, mode: s.mode,
		path: os.Getenv("PATH"), executable: s.install.Application, nodeOverride: s.nodePath}
	paths := [...]string{database, database + "-wal", database + "-shm",
		filepath.Join(s.home, NativeWorkStore), filepath.Join(s.home, NativeWorkConfig), "", s.install.Application}
	if s.stateDir != "" {
		paths[5] = filepath.Join(s.stateDir, NativeWorkIntent)
	}
	for i, path := range paths {
		if path == "" {
			continue
		}
		info, err := os.Stat(path)
		if i != 0 && os.IsNotExist(err) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() {
			return conversationRevision{}, false
		}
		revision.files[i] = stampOf(info)
	}
	encoded, err := json.Marshal(struct {
		Models []Model
		Direct *DirectSpec
	}{s.catalog, s.directCatalog})
	if err != nil {
		return conversationRevision{}, false
	}
	revision.catalog = sha256Hex(string(encoded))
	return revision, true
}

type conversationCache struct {
	epoch      atomic.Uint64
	mu         sync.RWMutex
	generation uint64
	revision   conversationRevision
	result     ConversationList
}

func (c *conversationCache) get(revision conversationRevision, generation uint64) (ConversationList, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.generation == generation && c.epoch.Load() == generation && c.revision == revision {
		return cloneConversations(c.result), true
	}
	return ConversationList{}, false
}

func (c *conversationCache) put(revision conversationRevision, generation uint64, result ConversationList) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.epoch.Load() == generation {
		c.revision, c.generation, c.result = revision, generation, cloneConversations(result)
	}
}

func (c *conversationCache) invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.epoch.Add(1)
	c.result = ConversationList{}
}

func cloneConversations(list ConversationList) ConversationList {
	list.Conversations = slices.Clone(list.Conversations)
	list.Models = slices.Clone(list.Models)
	for i := range list.Models {
		list.Models[i].SupportEfforts = slices.Clone(list.Models[i].SupportEfforts)
	}
	return list
}

type conversationExecutablesKey struct {
	install                 Installation
	override, path, pathExt string
}

type conversationExecutables struct {
	nodes   []conversationNodeCandidate
	stats   []fileStamp
	expires time.Time
}

var conversationExecutableCache struct {
	sync.RWMutex
	entries map[conversationExecutablesKey]conversationExecutables
}

func conversationExecCandidates(install Installation, override string, cached bool) []conversationNodeCandidate {
	if !cached {
		return conversationNodes(install, override)
	}
	key := conversationExecutablesKey{install: install, override: override, path: os.Getenv("PATH"), pathExt: os.Getenv("PATHEXT")}
	conversationExecutableCache.RLock()
	entry, found := conversationExecutableCache.entries[key]
	conversationExecutableCache.RUnlock()
	if found && time.Now().Before(entry.expires) {
		valid := true
		for i, node := range entry.nodes {
			info, err := os.Stat(node.path)
			if err != nil || stampOf(info) != entry.stats[i] {
				valid = false
				break
			}
		}
		if valid {
			return entry.nodes
		}
	}
	nodes := conversationNodes(install, override)
	if len(nodes) == 0 {
		return nodes
	}
	entry = conversationExecutables{nodes: nodes, stats: make([]fileStamp, len(nodes)), expires: time.Now().Add(time.Minute)}
	for i, node := range nodes {
		info, err := os.Stat(node.path)
		if err != nil {
			return nodes
		}
		entry.stats[i] = stampOf(info)
	}
	conversationExecutableCache.Lock()
	defer conversationExecutableCache.Unlock()
	if conversationExecutableCache.entries == nil {
		conversationExecutableCache.entries = make(map[conversationExecutablesKey]conversationExecutables)
	}
	if len(conversationExecutableCache.entries) >= 16 {
		for previous := range conversationExecutableCache.entries {
			delete(conversationExecutableCache.entries, previous)
			break
		}
	}
	conversationExecutableCache.entries[key] = entry
	return nodes
}
