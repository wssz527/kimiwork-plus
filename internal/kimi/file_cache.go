package kimi

import (
	"os"
	"path/filepath"
	"sync"
)

type fileStamp struct {
	Size     int64
	Modified int64
	Changed  int64
	Device   uint64
	Inode    uint64
	Mode     os.FileMode
}

func stampOf(info os.FileInfo) fileStamp {
	if info == nil {
		return fileStamp{}
	}
	device, inode, changed := fileIdentity(info)
	return fileStamp{Size: info.Size(), Modified: info.ModTime().UnixNano(), Changed: changed,
		Device: device, Inode: inode, Mode: info.Mode()}
}

func sameSnapshot(first, second os.FileInfo) bool {
	return first != nil && second != nil && stampOf(first) == stampOf(second) && os.SameFile(first, second)
}

type fileCacheEntry[T any] struct {
	info  os.FileInfo
	value T
}

type fileCache[T any] struct {
	mu      sync.RWMutex
	entries map[string]fileCacheEntry[T]
}

func (c *fileCache[T]) get(path string, info os.FileInfo) (T, bool) {
	c.mu.RLock()
	entry, ok := c.entries[path]
	c.mu.RUnlock()
	return entry.value, ok && sameSnapshot(entry.info, info)
}

func (c *fileCache[T]) put(path string, info os.FileInfo, value T) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]fileCacheEntry[T])
	}
	if len(c.entries) >= 32 {
		for key := range c.entries {
			delete(c.entries, key)
			break
		}
	}
	c.entries[path] = fileCacheEntry[T]{info: info, value: value}
}

func (c *fileCache[T]) invalidate(path string) {
	c.mu.Lock()
	delete(c.entries, path)
	c.mu.Unlock()
}

var jsonFileCache fileCache[map[string]any]
var intentFileCache fileCache[*nativeIntent]

// readJSONSnapshot returns an immutable view for status and readback callers.
func readJSONSnapshot(file string, limit int64) (map[string]any, string) {
	path := filepath.Clean(file)
	info, err := os.Lstat(path)
	if err != nil {
		return nil, "absent"
	}
	if !info.Mode().IsRegular() || info.Size() > limit || info.Size() <= 0 {
		return nil, "unsafe"
	}
	if cached, ok := jsonFileCache.get(path, info); ok {
		return cached, ""
	}
	document, kind := readJSONFile(path, limit)
	if kind == "" {
		if after, err := os.Lstat(path); err == nil && sameSnapshot(info, after) {
			jsonFileCache.put(path, info, document)
		}
	}
	return document, kind
}

func readIntentSnapshot(stateDir string) (*nativeIntent, error) {
	if stateDir == "" {
		return nil, nil
	}
	path := filepath.Join(stateDir, NativeWorkIntent)
	info, err := os.Lstat(path)
	if err != nil {
		return nil, nil
	}
	if cached, ok := intentFileCache.get(path, info); ok {
		return cached, nil
	}
	intent, err := readIntentFile(stateDir)
	if err == nil {
		if after, err := os.Lstat(path); err == nil && sameSnapshot(info, after) {
			intentFileCache.put(path, info, intent)
		}
	}
	return intent, err
}

func invalidateFileCache(path string) {
	clean := filepath.Clean(path)
	jsonFileCache.invalidate(clean)
	if filepath.Base(clean) == NativeWorkIntent {
		intentFileCache.invalidate(clean)
	}
}

type workHomeCache struct {
	mu    sync.RWMutex
	value workHomeSnapshot
}

type workHomeSnapshot struct {
	profile     string
	mode        string
	override    string
	home        string
	profileInfo os.FileInfo
	homeInfo    os.FileInfo
	storageInfo os.FileInfo
}

func (c *Controller) snapshotWorkHome(settings ControllerSettings) string {
	profile, override, mode := settings.UserDataDir, settings.KimiHome, settings.profileMode()
	if profile == "" {
		return ""
	}
	cache := &c.workHomeRead
	cache.mu.RLock()
	saved := cache.value
	cache.mu.RUnlock()
	profileInfo, profileErr := os.Stat(profile)
	var storageInfo os.FileInfo
	stableStorage := true
	if override == "" {
		var err error
		storageInfo, err = os.Lstat(filepath.Join(profile, storageFileName))
		stableStorage = err == nil || os.IsNotExist(err)
	}
	if saved.home != "" && saved.profile == profile && saved.override == override && saved.mode == mode && profileErr == nil &&
		sameSnapshot(saved.profileInfo, profileInfo) && stableStorage &&
		(sameSnapshot(saved.storageInfo, storageInfo) || saved.storageInfo == nil && storageInfo == nil) {
		if info, err := os.Stat(saved.home); err == nil && sameSnapshot(saved.homeInfo, info) {
			return saved.home
		}
	}
	resolve := ResolveKimiHome
	if mode == ProfileModeOfficial {
		resolve = ResolveOfficialKimiHome
	}
	home, err := resolve(profile, override)
	if err != nil {
		return ""
	}
	if profileErr != nil || !stableStorage {
		return home
	}
	if info, err := os.Stat(home); err == nil && info.IsDir() {
		if confirmed, err := resolve(profile, override); err == nil && confirmed == home {
			cache.mu.Lock()
			cache.value = workHomeSnapshot{profile, mode, override, home, profileInfo, info, storageInfo}
			cache.mu.Unlock()
		}
	}
	return home
}
