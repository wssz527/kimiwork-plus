//go:build !darwin && !windows

package extbridge

import (
	"context"
	"errors"
)

func verifyCertTrusted(context.Context, Profile, string, []byte, string) (bool, error) {
	return false, nil
}

func installCATrust(context.Context, string) error {
	return errors.New("cert_trust_unsupported_platform")
}

func uninstallCATrust(context.Context, string, string) error {
	return errors.New("cert_trust_unsupported_platform")
}
