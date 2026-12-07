package bridge

import (
	"errors"
	"os"
	"sync"
	"time"
)

type fileStamp struct {
	info  os.FileInfo
	known bool
}

func stampFile(path string) fileStamp {
	info, err := os.Lstat(path)
	return fileStamp{info: info, known: err == nil || errors.Is(err, os.ErrNotExist)}
}

func (s fileStamp) matches(other fileStamp) bool {
	return s.known && other.known && (s.info == nil && other.info == nil || sameFileVersion(s.info, other.info))
}

type fileCache[T any] struct {
	mu    sync.Mutex
	path  string
	key   string
	stamp fileStamp
	at    time.Time
	value T
}

func (c *fileCache[T]) get(path, key string, ttl time.Duration, read func() T) T {
	c.mu.Lock()
	defer c.mu.Unlock()
	stamp := stampFile(path)
	if c.path != path || c.key != key || !c.stamp.matches(stamp) || ttl > 0 && time.Since(c.at) >= ttl {
		c.path, c.key, c.stamp, c.at, c.value = path, key, stamp, time.Now(), read()
	}
	return c.value
}

func (c *fileCache[T]) invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stamp = fileStamp{}
}
