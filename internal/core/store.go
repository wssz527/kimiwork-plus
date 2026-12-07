package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

type Document map[string]any

type Store struct {
	mu       sync.RWMutex
	path     string
	snapshot storeSnapshot
}

type journal struct {
	Before string   `json:"before"`
	After  Document `json:"after"`
}

var ErrConflict = errors.New("configuration_conflict")

func Open(dir string) (*Store, error) {
	if err := PrivateDirectory(dir); err != nil {
		return nil, err
	}
	s := &Store{path: filepath.Join(dir, "gateway.json")}
	if err := s.recover(); err != nil {
		return nil, err
	}
	if _, err := os.Stat(s.path); errors.Is(err, os.ErrNotExist) {
		if err := AtomicJSON(s.path, emptyStoreDocument); err != nil {
			return nil, err
		}
	}
	_, _, err := s.Read()
	return s, err
}

func Revision(d Document) string {
	b, _ := json.Marshal(d)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

const maxConfigBytes = 4 << 20

var emptyStoreDocument = Document{"models": []any{}, "connections": []any{}, "subagents": Document{"mode": "inherit"}}
var emptyStoreRevision = Revision(emptyStoreDocument)

type storeSnapshot struct {
	info os.FileInfo
	doc  Document
	rev  string
}

func cloneDocument(d Document) Document {
	if d == nil {
		return nil
	}
	out := make(Document, len(d))
	for key, value := range d {
		out[key] = cloneValue(value)
	}
	return out
}

func cloneValue(value any) any {
	switch v := value.(type) {
	case Document:
		return cloneDocument(v)
	case map[string]any:
		return map[string]any(cloneDocument(Document(v)))
	case []any:
		if v == nil {
			return v
		}
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = cloneValue(item)
		}
		return out
	default:
		return value
	}
}

func (s *Store) read() (Document, string, error) {
	info, err := os.Lstat(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return emptyStoreDocument, emptyStoreRevision, nil
	}
	if err != nil {
		return nil, "", err
	}
	if privateFileAllowed(info, maxConfigBytes) && sameFileVersion(s.snapshot.info, info) {
		return s.snapshot.doc, s.snapshot.rev, nil
	}
	b, err := readPrivateFile(s.path, info, maxConfigBytes)
	if err != nil {
		return nil, "", err
	}
	checked, err := os.Lstat(s.path)
	if err != nil || !sameFileVersion(info, checked) {
		return nil, "", errors.New("private_file_changed")
	}
	var d Document
	if json.Unmarshal(b, &d) != nil || d == nil {
		return nil, "", errors.New("configuration_unavailable")
	}
	rev := Revision(d)
	s.snapshot = storeSnapshot{info, d, rev}
	return d, rev, nil
}

func (s *Store) Read() (Document, string, error) {
	s.mu.RLock()
	info, err := os.Lstat(s.path)
	if err == nil && privateFileAllowed(info, maxConfigBytes) && sameFileVersion(s.snapshot.info, info) {
		snap := s.snapshot
		s.mu.RUnlock()
		return cloneDocument(snap.doc), snap.rev, nil
	}
	s.mu.RUnlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	d, rev, err := s.read()
	return cloneDocument(d), rev, err
}

func (s *Store) Update(revision string, change func(Document) error) (Document, string, error) {
	d, rev, err := s.Prepare(revision, change)
	if err != nil {
		return nil, "", err
	}
	return s.Commit(d, rev)
}

func (s *Store) Prepare(revision string, change func(Document) error) (Document, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, rev, err := s.read()
	if err != nil {
		return nil, "", err
	}
	if revision == "" || revision != rev {
		return nil, "", ErrConflict
	}
	d = cloneDocument(d)
	if err := change(d); err != nil {
		return nil, "", err
	}
	return d, rev, nil
}

func (s *Store) Commit(d Document, revision string) (Document, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, rev, err := s.read()
	if err != nil {
		return nil, "", err
	}
	if revision == "" || revision != rev {
		return nil, "", ErrConflict
	}
	d = cloneDocument(d)
	if err := validate(d, true); err != nil {
		return nil, "", err
	}
	journalPath := s.path + ".journal"
	encodedJournal, err := json.MarshalIndent(journal{Before: rev, After: d}, "", "  ")
	if err != nil {
		return nil, "", err
	}
	if len(encodedJournal)+1 > maxConfigBytes {
		return nil, "", errors.New("private_file_too_large")
	}
	if _, err := writeJSONFile(journalPath, encodedJournal, false); err != nil {
		return nil, "", err
	}
	abort := func(err error) (Document, string, error) {
		if cleanup := os.Remove(journalPath); cleanup != nil && !errors.Is(cleanup, os.ErrNotExist) {
			return nil, "", errors.Join(err, cleanup)
		}
		return nil, "", err
	}
	_, latest, err := s.read()
	if err != nil || latest != rev {
		return abort(ErrConflict)
	}
	encoded, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return abort(err)
	}
	if len(encoded)+1 > maxConfigBytes {
		return abort(errors.New("private_file_too_large"))
	}
	var actual Document
	if json.Unmarshal(encoded, &actual) != nil || actual == nil {
		return abort(errors.New("configuration_readback_failed"))
	}
	newRev := Revision(actual)
	if newRev != Revision(d) {
		return abort(errors.New("configuration_readback_failed"))
	}
	written, err := writeJSONFile(s.path, encoded, true)
	if err != nil {
		return abort(err)
	}
	checked, err := os.Lstat(s.path)
	if err != nil || !privateFileAllowed(checked, maxConfigBytes) || !sameFileVersion(written, checked) {
		return abort(errors.New("configuration_readback_failed"))
	}
	s.snapshot = storeSnapshot{checked, actual, newRev}
	if err := os.Remove(s.path + ".journal"); err != nil {
		return nil, "", err
	}
	return cloneDocument(actual), newRev, nil
}

func (s *Store) recover() error {
	b, err := ReadPrivateFile(s.path+".journal", 4<<20)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var j journal
	if json.Unmarshal(b, &j) != nil || j.After == nil {
		return errors.New("configuration_recovery_invalid")
	}
	_, rev, err := s.read()
	if err != nil {
		return err
	}
	if rev != j.Before && rev != Revision(j.After) {
		return errors.New("configuration_recovery_conflict")
	}
	if rev == j.Before {
		if err := validate(j.After, true); err != nil {
			return err
		}
		if err := AtomicJSON(s.path, j.After); err != nil {
			return err
		}
	}
	_, rev, err = s.read()
	if err != nil || rev != Revision(j.After) {
		return errors.New("configuration_readback_failed")
	}
	return os.Remove(s.path + ".journal")
}

func AtomicJSON(path string, value any) error {
	b, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	_, err = writeJSONFile(path, b, false)
	return err
}

func writeJSONFile(path string, encoded []byte, trackVersion bool) (os.FileInfo, error) {
	f, err := os.CreateTemp(filepath.Dir(path), ".transaction-*")
	if err != nil {
		return nil, err
	}
	name := f.Name()
	defer os.Remove(name)
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(append(encoded, '\n'))
	}
	if err == nil {
		err = f.Sync()
	}
	var info os.FileInfo
	if err == nil && trackVersion {
		info, err = f.Stat()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	return info, os.Rename(name, path)
}
