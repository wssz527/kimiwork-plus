package kimi

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// EntryPath is the official main-process bundle inside app.asar. Nothing else
// in the archive is read.
const EntryPath = "out/main/index.js"

const (
	maxHeaderBytes = 64 * 1024 * 1024
	maxEntryBytes  = 512 * 1024 * 1024
)

var ErrAsarUnreadable = errors.New("asar_unreadable")

type asarArchive struct {
	file *os.File
	base int64
	size int64
	root *asarNode
}

type asarNode struct {
	Files  map[string]*asarNode `json:"files"`
	Size   asarNumber           `json:"size"`
	Offset asarNumber           `json:"offset"`
}

type asarNumber struct {
	value int64
	valid bool
}

func (n *asarNumber) UnmarshalJSON(raw []byte) error {
	text := string(raw)
	if raw[0] == '"' {
		value, err := strconv.Unquote(text)
		if err != nil {
			return err
		}
		text = strings.TrimSpace(value)
	}
	number, err := strconv.ParseInt(text, 10, 64)
	*n = asarNumber{value: number, valid: err == nil}
	return nil
}

// openAsar reads the pickle header and indexes offsets relative to the payload.
func openAsar(path string) (*asarArchive, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	archive, err := parseAsar(file)
	if err != nil {
		_ = file.Close()
	}
	return archive, err
}

func parseAsar(file *os.File) (*asarArchive, error) {
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, ErrAsarUnreadable
	}
	var head [16]byte
	if _, err := io.ReadFull(file, head[:]); err != nil {
		return nil, ErrAsarUnreadable
	}
	outer := int64(binary.LittleEndian.Uint32(head[4:8]))
	inner := int64(binary.LittleEndian.Uint32(head[8:12]))
	jsonSize := int64(binary.LittleEndian.Uint32(head[12:16]))
	base := 8 + outer
	if binary.LittleEndian.Uint32(head[:4]) != 4 || jsonSize <= 0 || jsonSize > maxHeaderBytes ||
		outer < 8+jsonSize || outer%4 != 0 || inner != outer-4 || base > info.Size() {
		return nil, ErrAsarUnreadable
	}
	document := make([]byte, jsonSize)
	if _, err := io.ReadFull(file, document); err != nil {
		return nil, ErrAsarUnreadable
	}
	var root *asarNode
	if err := json.Unmarshal(document, &root); err != nil || root == nil {
		return nil, ErrAsarUnreadable
	}
	return &asarArchive{file: file, base: base, size: info.Size(), root: root}, nil
}

func (a *asarArchive) find(path string) *asarNode {
	current := a.root
	for path != "" {
		part, rest, _ := strings.Cut(path, "/")
		current = current.Files[part]
		if current == nil {
			return nil
		}
		path = rest
	}
	return current
}

// ReadAsarEntry extracts one file from an asar archive.
func ReadAsarEntry(file, entryPath string) (string, error) {
	archive, err := openAsar(file)
	if err != nil {
		return "", err
	}
	defer archive.file.Close()
	return archive.ReadEntry(entryPath)
}

func (a *asarArchive) ReadEntry(entryPath string) (string, error) {
	return a.readEntryLimit(entryPath, maxEntryBytes)
}

func (a *asarArchive) readEntryLimit(entryPath string, limit int64) (string, error) {
	if entryPath == "" {
		entryPath = EntryPath
	}
	if strings.HasSuffix(entryPath, "/") {
		return "", ErrAsarUnreadable
	}
	node := a.find(entryPath)
	if node == nil {
		return "", ErrAsarUnreadable
	}
	size, offset := node.Size.value, node.Offset.value
	payloadSize := a.size - a.base
	if !node.Size.valid || !node.Offset.valid || size <= 0 || size > limit || offset < 0 ||
		offset > payloadSize || size > payloadSize-offset {
		return "", ErrAsarUnreadable
	}
	body := make([]byte, size)
	if _, err := a.file.ReadAt(body, a.base+offset); err != nil {
		return "", ErrAsarUnreadable
	}
	return string(body), nil
}

// ListAsarEntries lists regular file paths under a slash-separated prefix.
func ListAsarEntries(file, dirPrefix string) ([]string, error) {
	archive, err := openAsar(file)
	if err != nil {
		return nil, err
	}
	defer archive.file.Close()
	return archive.ListEntries(dirPrefix)
}

func (a *asarArchive) ListEntries(dirPrefix string) ([]string, error) {
	prefix := strings.Trim(dirPrefix, "/")
	current := a.find(prefix)
	if current == nil {
		return nil, ErrAsarUnreadable
	}
	var out []string
	var walk func(n *asarNode, p string)
	walk = func(n *asarNode, p string) {
		for name, child := range n.Files {
			if child == nil {
				continue
			}
			full := name
			if p != "" {
				full = p + "/" + name
			}
			if child.Files != nil {
				walk(child, full)
				continue
			}
			out = append(out, full)
		}
	}
	walk(current, prefix)
	return SortedIDs(out), nil
}

// HashFile is the archive digest reported next to a probe result.
func HashFile(file string) (string, error) {
	handle, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer handle.Close()
	return hashReader(handle)
}

func hashReader(reader io.Reader) (string, error) {
	digest := sha256.New()
	if _, err := io.Copy(digest, reader); err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

var plistVersion = regexp.MustCompile(`<key>CFBundleShortVersionString</key>\s*<string>([^<]+)</string>`)

// InstalledVersion prefers the archive's own package.json, then the macOS
// bundle plist. An unreadable install answers empty, never a guess.
func InstalledVersion(archiveFile string) string {
	return cachedInstalledVersion(archiveFile)
}

func archivePackageVersion(archive *asarArchive) string {
	text, err := archive.readEntryLimit("package.json", 1<<20)
	if err != nil {
		return ""
	}
	var manifest struct {
		Version string `json:"version"`
	}
	if json.Unmarshal([]byte(text), &manifest) == nil && len(manifest.Version) <= 128 {
		return manifest.Version
	}
	return ""
}

func archiveVersion(archiveFile string, archive *asarArchive) string {
	if archive != nil {
		if version := archivePackageVersion(archive); version != "" {
			return version
		}
	}
	plist := filepath.Join(filepath.Dir(filepath.Dir(archiveFile)), "Info.plist")
	if data, err := os.ReadFile(plist); err == nil {
		if match := plistVersion.FindSubmatch(data); match != nil {
			return string(match[1])
		}
	}
	return ""
}
