//go:build !windows && !darwin

package launcher

import (
	"errors"
	"runtime"
)

func (m *Manager) Inspect() Status {
	return Status{
		Platform:  runtime.GOOS,
		Supported: false,
		Kind:      KindUnsupported,
		State:     StateUnsupported,
	}
}

func (m *Manager) Enable() (Status, error) {
	return m.Inspect(), errors.New("launcher_unsupported_platform")
}

func (m *Manager) Disable() (Status, error) {
	return m.Inspect(), errors.New("launcher_unsupported_platform")
}

func (m *Manager) Reveal() error {
	return errors.New("launcher_unsupported_platform")
}
