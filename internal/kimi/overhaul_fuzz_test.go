package kimi

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func FuzzReadAsarEntry(f *testing.F) {
	path := filepath.Join(f.TempDir(), "fuzz.asar")
	valid, err := os.ReadFile(buildTestAsar(f, map[string]string{EntryPath: "const fixture = true;"}))
	if err != nil {
		f.Fatal(err)
	}
	f.Add(valid, EntryPath)
	f.Add(valid[:12], EntryPath)
	shortHeader := bytes.Clone(valid)
	binary.LittleEndian.PutUint32(shortHeader[4:8], 8)
	f.Add(shortHeader, EntryPath)
	f.Fuzz(func(t *testing.T, data []byte, entry string) {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		body, err := ReadAsarEntry(path, entry)
		if err == nil && (body == "" || len(body) > len(data) || len(body) > maxEntryBytes) {
			t.Fatalf("entry exceeds archive bounds: entry=%d archive=%d", len(body), len(data))
		}
	})
}

func FuzzParseWindowsShortcutTarget(f *testing.F) {
	header := make([]byte, lnkHeaderSize)
	binary.LittleEndian.PutUint32(header, lnkHeaderSize)
	copy(header[4:], shellLinkCLSID[:])
	f.Add(header)
	f.Add([]byte{76, 0, 0, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		target := parseWindowsShortcutTarget(data, nil)
		if strings.ContainsRune(target, 0) {
			t.Fatal("target contains an embedded NUL")
		}
	})
}

func FuzzParseWindowsJunctionTarget(f *testing.F) {
	f.Add(buildTestMountPointBuffer(windowsReparseTagMountPoint, `\??\C:\Kimi Work\profile`, `C:\Kimi Work\profile`))
	f.Add(buildTestMountPointBuffer(windowsReparseTagMountPoint, `\??\C:\..\outside`, ""))
	f.Add([]byte{1, 2, 3})
	f.Fuzz(func(t *testing.T, data []byte) {
		path, ok := parseWindowsJunctionTarget(data)
		if !ok {
			return
		}
		if len(path) < 3 || path[1:3] != `:\` || strings.ContainsAny(path, "\x00/") {
			t.Fatalf("invalid local junction path %q", path)
		}
		for component := range strings.SplitSeq(path[3:], `\`) {
			if component == "." || component == ".." {
				t.Fatalf("non-canonical junction path %q", path)
			}
		}
	})
}

func FuzzCDPPipeReadLoop(f *testing.F) {
	f.Add([]byte("{}\x00"), uint16(16))
	f.Add([]byte("truncated"), uint16(4))
	f.Fuzz(func(t *testing.T, data []byte, chunkSize uint16) {
		reader := bufio.NewReaderSize(bytes.NewReader(data), int(chunkSize%1024)+16)
		for {
			frame, err := readCDPFrame(reader)
			terminator := bytes.IndexByte(data, 0)
			length := len(data)
			if terminator >= 0 {
				length = terminator + 1
			}
			switch {
			case length > MaxFrameBytes || terminator < 0 && length == MaxFrameBytes:
				if !errors.Is(err, ErrMessageTooLarge) {
					t.Fatalf("oversized frame: %v", err)
				}
				return
			case terminator < 0:
				if !errors.Is(err, io.EOF) {
					t.Fatalf("truncated frame: %v", err)
				}
				return
			case err != nil || !bytes.Equal(frame, data[:terminator]):
				t.Fatalf("frame differs from NUL-delimited input: %v", err)
			}
			data = data[length:]
		}
	})
}

func FuzzTOMLSurfaceScan(f *testing.F) {
	f.Add("[context]\r\ntrigger_ratio = 0.8 # keep\n")
	f.Add("[[models]]\rvalue = 'unclosed")
	f.Add("[\"unterminated\nvalue='''\n")
	f.Fuzz(func(t *testing.T, raw string) {
		if got := joinTOML(splitTOML(raw)); got != raw {
			t.Fatal("TOML physical lines failed to round-trip")
		}
		_ = scanContext(raw)
		_ = scanServices(raw)
		_ = scanConfig(raw)
	})
}
