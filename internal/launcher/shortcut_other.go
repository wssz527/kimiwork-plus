//go:build !windows

package launcher

func (m *Manager) RefreshManagedShortcut() error { return nil }
