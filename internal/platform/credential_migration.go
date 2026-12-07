package platform

import (
	"errors"
	"sync"
)

type migratingCredentialStore struct {
	mu           sync.Mutex
	current      Credentials
	legacy       Credentials
	legacyAbsent map[string]struct{}
}

func (m *migratingCredentialStore) Get(key string) (string, error) {
	return m.get(key, false)
}

func (m *migratingCredentialStore) GetVisible(key string) (string, error) {
	return m.get(key, true)
}

func (m *migratingCredentialStore) get(key string, visible bool) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	value, err := m.current.Get(key)
	if !errors.Is(err, ErrCredentialMissing) {
		return value, err
	}
	if _, absent := m.legacyAbsent[key]; absent {
		return "", ErrCredentialMissing
	}
	legacy, supportsVisible := m.legacy.(interface{ GetVisible(string) (string, error) })
	if visible && supportsVisible {
		value, err = legacy.GetVisible(key)
	} else {
		value, err = m.legacy.Get(key)
	}
	if err != nil {
		if errors.Is(err, ErrCredentialMissing) {
			m.rememberLegacyAbsent(key)
		}
		return "", err
	}
	if err := m.saveCurrent(key, value); err != nil {
		return "", err
	}
	return value, nil
}

func (m *migratingCredentialStore) rememberLegacyAbsent(key string) {
	if m.legacyAbsent == nil {
		m.legacyAbsent = make(map[string]struct{})
	}
	if len(m.legacyAbsent) >= 1024 {
		clear(m.legacyAbsent)
	}
	m.legacyAbsent[key] = struct{}{}
}

func (m *migratingCredentialStore) deleteLegacy(key string) {
	if _, absent := m.legacyAbsent[key]; absent {
		return
	}
	if err := m.legacy.Delete(key); err == nil || errors.Is(err, ErrCredentialMissing) {
		m.rememberLegacyAbsent(key)
	}
}

func (m *migratingCredentialStore) Set(key, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.saveCurrent(key, value)
}

func (m *migratingCredentialStore) SetVisible(key, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.saveCurrent(key, value)
}

func (m *migratingCredentialStore) SessionVisible() bool { return true }

func (m *migratingCredentialStore) saveCurrent(key, value string) error {
	if err := m.current.Set(key, value); err != nil {
		return err
	}
	actual, err := m.current.Get(key)
	if err != nil {
		_ = m.current.Delete(key)
		return err
	}
	if actual != value {
		_ = m.current.Delete(key)
		return ErrCredentialReadbackMismatch
	}
	// A legacy ACL failure must not make a verified local credential unusable.
	m.deleteLegacy(key)
	return nil
}

func (m *migratingCredentialStore) Delete(key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.current.Delete(key); err != nil {
		return err
	}
	m.deleteLegacy(key)
	return nil
}
