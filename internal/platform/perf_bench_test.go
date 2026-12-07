package platform

import (
	"errors"
	"path/filepath"
	"testing"
)

func BenchmarkLocalSecretStore_GetSet(b *testing.B) {
	home := b.TempDir()
	b.Setenv("HOME", home)
	b.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	b.Setenv("AppData", home)
	store, err := newLocalSecretStore("benchmark")
	if err != nil {
		b.Fatal(err)
	}
	const key, value = "benchmark-key", "benchmark-value"
	if err := store.Set(key, value); err != nil {
		b.Fatal(err)
	}
	b.Run("Get", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if got, err := store.Get(key); err != nil || got != value {
				b.Fatalf("Get returned %q, %v", got, err)
			}
		}
	})
	b.Run("Set", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if err := store.Set(key, value); err != nil {
				b.Fatal(err)
			}
		}
	})
}

type benchmarkCredentials struct {
	values map[string]string
	calls  int
}

func (m *benchmarkCredentials) Get(key string) (string, error) {
	m.calls++
	if value, ok := m.values[key]; ok {
		return value, nil
	}
	return "", ErrCredentialMissing
}

func (m *benchmarkCredentials) Set(key, value string) error {
	m.values[key] = value
	return nil
}

func (m *benchmarkCredentials) Delete(key string) error {
	m.calls++
	delete(m.values, key)
	return nil
}

func BenchmarkMigratingStore_LegacyAbsentMiss(b *testing.B) {
	current := &benchmarkCredentials{values: make(map[string]string)}
	legacy := &benchmarkCredentials{}
	store := &migratingCredentialStore{current: current, legacy: legacy}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := store.Get("key"); !errors.Is(err, ErrCredentialMissing) {
			b.Fatal(err)
		}
		if err := store.Set("key", "value"); err != nil {
			b.Fatal(err)
		}
		if err := store.Delete("key"); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(legacy.calls), "legacy_calls")
	b.ReportMetric(float64(legacy.calls)/float64(b.N), "legacy_calls/op")
}
