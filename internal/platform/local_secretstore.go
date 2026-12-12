package platform

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
)

const (
	localMasterKeySize = 32
	localSecretV2      = "KimiWorkSecret\x00\x02"
)

var errLocalMasterKey = errors.New("credential_master_key_invalid")

type localSecretStore struct {
	dir        string
	service    string
	masterMu   sync.Mutex
	masterInfo os.FileInfo
	masterAEAD cipher.AEAD
}

func newLocalSecretStore(service string) (Credentials, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(base, StateDirName, "secrets", service)
	if _, err := EnsurePrivateDir(dir); err != nil {
		return nil, err
	}
	return &localSecretStore{dir: dir, service: service}, nil
}

func (s *localSecretStore) path(key string) string {
	name := hex.EncodeToString([]byte(key))
	if len(name)+len(".bin.")+32+len(".tmp") > 255 {
		digest := sha256.Sum256([]byte(key))
		name = hex.EncodeToString(digest[:])
	}
	return filepath.Join(s.dir, name+".bin")
}

func (s *localSecretStore) Get(key string) (string, error) {
	if err := validateKey(key); err != nil {
		return "", err
	}
	data, err := readSecretFile(s.path(key), credentialLimit(key)+28+len(localSecretV2))
	if errors.Is(err, os.ErrNotExist) {
		return "", ErrCredentialMissing
	}
	if err != nil {
		return "", err
	}
	aad := s.service
	if body, ok := bytes.CutPrefix(data, []byte(localSecretV2)); ok {
		data = body
		aad += "\x00" + key
	}
	if len(data) > credentialLimit(key)+28 {
		return "", ErrCredentialAccessDenied
	}
	gcm, err := s.aead(false)
	if err != nil {
		return "", err
	}
	if len(data) < gcm.NonceSize()+gcm.Overhead() {
		return "", ErrCredentialAccessDenied
	}
	plain, err := gcm.Open(nil, data[:gcm.NonceSize()], data[gcm.NonceSize():], []byte(aad))
	if err != nil {
		return "", ErrCredentialAccessDenied
	}
	defer clear(plain)
	return string(plain), nil
}

func (s *localSecretStore) Set(key, value string) error {
	if err := validateKey(key); err != nil {
		return err
	}
	if len(value) > credentialLimit(key) {
		return ErrCredentialInvalid
	}
	gcm, err := s.aead(true)
	if err != nil {
		return err
	}
	blob := make([]byte, len(localSecretV2)+gcm.NonceSize(), len(localSecretV2)+gcm.NonceSize()+gcm.Overhead()+len(value))
	copy(blob, localSecretV2)
	nonce := blob[len(localSecretV2):]
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	plain := []byte(value)
	defer clear(plain)
	blob = gcm.Seal(blob, nonce, plain, []byte(s.service+"\x00"+key))
	return writeFileAtomic(s.path(key), blob, 0o600)
}

func (s *localSecretStore) Delete(key string) error {
	if err := validateKey(key); err != nil {
		return err
	}
	err := os.Remove(s.path(key))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (s *localSecretStore) aead(create bool) (cipher.AEAD, error) {
	s.masterMu.Lock()
	defer s.masterMu.Unlock()
	path := filepath.Join(filepath.Dir(s.dir), "master.key")
	info, err := os.Lstat(path)
	if err == nil && info.Mode().IsRegular() && info.Mode().Perm() == 0o600 && info.Size() == localMasterKeySize &&
		s.masterInfo != nil && info.ModTime() == s.masterInfo.ModTime() && os.SameFile(info, s.masterInfo) {
		return s.masterAEAD, nil
	}
	s.masterInfo, s.masterAEAD = nil, nil
	var key []byte
	if create && errors.Is(err, os.ErrNotExist) {
		key, err = localMasterKey()
	} else if err == nil {
		key, err = readLocalMasterKey(path)
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil, errLocalMasterKey
	}
	if err != nil {
		return nil, err
	}
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if after, statErr := os.Lstat(path); statErr == nil && (info == nil || os.SameFile(info, after) && info.ModTime() == after.ModTime()) {
		s.masterInfo, s.masterAEAD = after, gcm
	}
	return gcm, nil
}

func readSecretFile(path string, limit int) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > int64(limit) {
		return nil, ErrCredentialAccessDenied
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || opened.Size() > int64(limit) {
		return nil, ErrCredentialAccessDenied
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if len(data) > limit {
		return nil, ErrCredentialAccessDenied
	}
	return data, err
}

func localMasterKeyPath() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, StateDirName, "secrets", "master.key"), nil
}

func localMasterKey() ([]byte, error) {
	path, err := localMasterKeyPath()
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(path)
	if _, err := EnsurePrivateDir(dir); err != nil {
		return nil, err
	}
	key, err := readLocalMasterKey(path)
	if err == nil {
		return key, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	key = make([]byte, localMasterKeySize)
	if _, err := rand.Read(key); err != nil {
		clear(key)
		return nil, err
	}
	temporary, err := stagedPrivateFile(path, key, 0o600)
	if err != nil {
		clear(key)
		return nil, err
	}
	defer os.Remove(temporary)
	if err := os.Link(temporary, path); err != nil {
		clear(key)
		if existing, readErr := readLocalMasterKey(path); readErr == nil {
			return existing, nil
		}
		return nil, err
	}
	return key, nil
}

func readLocalMasterKey(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() != localMasterKeySize {
		return nil, errLocalMasterKey
	}
	if info.Mode().Perm() != 0o600 {
		if err := os.Chmod(path, 0o600); err != nil {
			return nil, err
		}
	}
	key, err := readSecretFile(path, localMasterKeySize)
	if err != nil {
		return nil, err
	}
	if len(key) != localMasterKeySize {
		clear(key)
		return nil, errLocalMasterKey
	}
	return key, nil
}
