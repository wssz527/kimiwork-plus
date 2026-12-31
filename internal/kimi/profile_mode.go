package kimi

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

const (
	ProfileModeOfficial           = "official"
	ProfileModeIsolated           = "isolated"
	ProfileModeExistingAuthorized = "existing-authorized"
)

var ErrProfileModeUnsupported = errors.New("profile_mode_existing_authorized_unsupported")

type ProfileStatus struct {
	Mode          string `json:"mode"`
	Implemented   bool   `json:"implemented"`
	CanReuseLogin bool   `json:"canReuseLogin"`
	Reason        string `json:"reason,omitempty"`
	ProfileDigest string `json:"profileDigest,omitempty"`
	ScopeDigest   string `json:"scopeDigest,omitempty"`
	ModeDigest    string `json:"modeDigest,omitempty"`
}

func (s ControllerSettings) profileMode() string {
	if s.ProfileMode == "" {
		return ProfileModeOfficial
	}
	return s.ProfileMode
}

func OfficialProfileDirectory() (string, error) {
	switch runtime.GOOS {
	case "darwin":
		home, err := os.UserHomeDir()
		if err != nil {
			return "", errors.New("existing_login_profile_unavailable")
		}
		return filepath.Join(home, "Library", "Application Support", "kimi-desktop"), nil
	case "windows":
		root, err := os.UserConfigDir()
		if err != nil {
			return "", errors.New("existing_login_profile_unavailable")
		}
		return filepath.Join(root, "kimi-desktop"), nil
	default:
		return "", ErrProfileModeUnsupported
	}
}

func existingLoginDirectory() (string, error) {
	path, err := OfficialProfileDirectory()
	if err != nil {
		return "", err
	}
	if err := validateExistingProfileDirectory(path); err != nil {
		return "", err
	}
	return path, nil
}

func (c *Controller) ProfileStatus() ProfileStatus {
	c.mu.Lock()
	settings := c.settings
	account := settings.AccountScope
	c.mu.Unlock()
	_, available := existingLoginDirectory()
	mode := settings.profileMode()
	implemented := mode == ProfileModeIsolated ||
		(mode == ProfileModeOfficial && settings.UserDataDir != "" && (runtime.GOOS == "darwin" || runtime.GOOS == "windows")) ||
		(mode == ProfileModeExistingAuthorized && runtime.GOOS == "darwin" && settings.LoginDataDir != "")
	status := ProfileStatus{Mode: mode, Implemented: implemented, CanReuseLogin: available == nil}
	if !implemented {
		status.Reason = ErrProfileModeUnsupported.Error()
	}
	if settings.UserDataDir != "" {
		status.ProfileDigest = sha256Hex(filepath.Clean(settings.UserDataDir))
	}
	status.ScopeDigest = sha256If(account)
	status.ModeDigest = sha256Hex(stableJSON(map[string]any{"mode": mode,
		"profile": status.ProfileDigest, "scope": status.ScopeDigest}))
	return status
}

func (c *Controller) requireSupportedProfileMode() error {
	c.mu.Lock()
	settings := c.settings
	c.mu.Unlock()
	switch settings.profileMode() {
	case ProfileModeIsolated:
		return nil
	case ProfileModeOfficial:
		if settings.UserDataDir != "" && (runtime.GOOS == "darwin" || runtime.GOOS == "windows") {
			return nil
		}
	case ProfileModeExistingAuthorized:
		if runtime.GOOS == "darwin" && settings.LoginDataDir != "" {
			return nil
		}
	}
	return ErrProfileModeUnsupported
}

func openOfficialWorkURL(ctx context.Context, application string) error {
	const workURL = "kimi-work://home"
	switch runtime.GOOS {
	case "darwin":
		bundle := filepath.Dir(filepath.Dir(filepath.Dir(application)))
		command := exec.CommandContext(ctx, "/usr/bin/open", "-a", bundle, workURL)
		if err := command.Run(); err != nil {
			return errors.New("native_bridge_activation_refused")
		}
		return nil
	case "windows":
		// On Windows, executing `Kimi.exe kimi-work://home` via Run() blocks until
		// that process exits (which never returns if single-instance handoff races
		// or creates a new long-lived window). Start non-blockingly and release so
		// we never stall c.lifecycle.Lock() or kill the newly opened window on timeout.
		command := exec.Command(application, workURL)
		if err := command.Start(); err != nil {
			return errors.New("native_bridge_activation_refused")
		}
		if command.Process != nil {
			_ = command.Process.Release()
		}
		return nil
	default:
		return nil
	}
}

func (c *Controller) OpenWork(ctx context.Context) error {
	c.lifecycle.Lock()
	defer c.lifecycle.Unlock()
	c.reapChildLocked()
	c.mu.Lock()
	actions := c.actions
	settings := c.settings
	c.mu.Unlock()
	if settings.profileMode() == ProfileModeOfficial && settings.Installation.Application != "" {
		managedAlive := c.managedChildAlive()
		if managedAlive && actions != nil {
			if status, err := actions.ActivateWork(ctx); err == nil && status.OK {
				return nil
			}
		}
		shouldOpen := managedAlive
		if !shouldOpen {
			// If official Kimi is already running independently (unmanaged),
			// focus it directly instead of falling through to ensureManagedKimi
			// which would fail with ErrUnmanagedKimiRunning or force a restart.
			if pids, known, _ := WithIdentityTimeout(settings.Installation.Application); known && len(pids) > 0 {
				shouldOpen = true
			}
		}
		if shouldOpen && (runtime.GOOS == "darwin" || runtime.GOOS == "windows") {
			return openOfficialWorkURL(ctx, settings.Installation.Application)
		}
	}
	if actions == nil {
		return errors.New("native_bridge_waiting_work")
	}
	result, err := actions.ActivateWork(ctx)
	if err != nil {
		return err
	}
	if !result.OK {
		return errors.New(result.Reason)
	}
	return nil
}

func (c *Controller) StartOfficial(ctx context.Context) error {
	c.lifecycle.Lock()
	defer c.lifecycle.Unlock()
	return c.startOfficial(ctx)
}

func (c *Controller) startOfficial(ctx context.Context) error {
	profile, err := OfficialProfileDirectory()
	if err != nil {
		return err
	}
	c.reapChildLocked()
	c.reconcileMu.Lock()
	c.mu.Lock()
	if c.isolation != nil && c.child == nil {
		c.mu.Unlock()
		c.reconcileMu.Unlock()
		return errWorkStorageConflict
	}
	if c.child != nil && c.settings.profileMode() != ProfileModeOfficial {
		c.mu.Unlock()
		c.reconcileMu.Unlock()
		return errors.New("profile_mode_change_requires_exit")
	}
	c.settings.ProfileMode = ProfileModeOfficial
	c.settings.UserDataDir = profile
	c.settings.LoginDataDir = profile
	// The profile directory changed, so every reconcile that read the previous
	// one is now about the wrong tree.
	c.settingsGen++
	c.mu.Unlock()
	c.reconcileMu.Unlock()
	return c.start(ctx)
}

func (c *Controller) StartWithExistingLogin(ctx context.Context) error {
	c.lifecycle.Lock()
	defer c.lifecycle.Unlock()
	profile, err := existingLoginDirectory()
	if err != nil {
		return err
	}
	c.reapChildLocked()
	c.reconcileMu.Lock()
	c.mu.Lock()
	if c.isolation != nil && c.child == nil {
		c.mu.Unlock()
		c.reconcileMu.Unlock()
		return errWorkStorageConflict
	}
	if c.child != nil && c.settings.profileMode() != ProfileModeExistingAuthorized {
		c.mu.Unlock()
		c.reconcileMu.Unlock()
		return errors.New("profile_mode_change_requires_exit")
	}
	c.settings.ProfileMode = ProfileModeExistingAuthorized
	c.settings.LoginDataDir = profile
	c.settings.UserDataDir = ProfileDirectoryForManagedChild(c.settings.StateDir)
	// The profile directory changed, so every reconcile that read the previous
	// one is now about the wrong tree.
	c.settingsGen++
	c.mu.Unlock()
	c.reconcileMu.Unlock()
	return c.start(ctx)
}

func (c *Controller) restoreWorkIsolation() error {
	c.mu.Lock()
	lease := c.isolation
	child := c.child
	c.mu.Unlock()
	if lease != nil && child != nil {
		select {
		case <-child.Exit():
		default:
			return errors.New("work_storage_restore_requires_exit")
		}
	}
	if err := lease.Restore(); err != nil {
		return err
	}
	c.mu.Lock()
	if c.isolation == lease {
		c.isolation = nil
	}
	c.mu.Unlock()
	return nil
}

var existingLoginStorageCache fileCache[bool]

func verifyExistingLoginStorage(installation Installation) error {
	info, statErr := os.Stat(installation.Archive)
	if statErr != nil || !info.Mode().IsRegular() {
		return errors.New("work_storage_contract_unverified")
	}
	win := runtime.GOOS == "windows" || installation.Platform == "win32" || installation.Platform == "windows"
	cacheKey := installation.Archive + "|storage-contract"
	if win {
		cacheKey += "|win"
	}
	if ok, found := existingLoginStorageCache.get(cacheKey, info); found {
		if ok {
			return nil
		}
		return errors.New("work_storage_contract_unverified")
	}
	archive, err := openAsar(installation.Archive)
	if err != nil {
		return errors.New("work_storage_contract_unverified")
	}
	entryPath := entryArchivePath(archive)
	_ = archive.file.Close()

	archive, err = openAsar(installation.Archive)
	if err != nil {
		return errors.New("work_storage_contract_unverified")
	}
	defer archive.file.Close()
	source, err := archive.readEntryLimit(entryPath, maxWorkerInput)
	if err != nil {
		return errors.New("work_storage_contract_unverified")
	}
	modules := map[string]string{entryPath: source}
	for _, p := range reachableModulePaths(entryPath, func(p string) (string, bool) {
		text, err := archive.readEntryLimit(p, maxSingleModuleBytes)
		return text, err == nil
	}) {
		if text, rerr := archive.readEntryLimit(p, maxSingleModuleBytes); rerr == nil {
			modules[p] = text
		}
	}
	ok := verifyWorkStoragePointerModules(entryPath, modules, win)
	if current, err := os.Stat(installation.Archive); err != nil || !sameSnapshot(info, current) {
		return errors.New("work_storage_contract_unverified")
	}
	existingLoginStorageCache.put(cacheKey, info, ok)
	if !ok {
		return errors.New("work_storage_contract_unverified")
	}
	return nil
}
