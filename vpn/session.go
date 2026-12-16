/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package vpn

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/internal/config"
	"github.com/mikeb26/spotsh/provider"
	"github.com/mikeb26/spotsh/ssh"
)

const sessionFileName = "vpn-session.json"

// Session identifies the remote instance for the active local WireGuard tunnel.
type Session struct {
	ProviderID provider.ProviderID `json:"provider_id"`
	Region     provider.RegionID   `json:"region"`
	InstanceID spotsh.InstanceID   `json:"instance_id"`
}

// StartSession sets up WireGuard and records the local tunnel's instance.
// If saving the session fails, it restores local routing before returning.
func StartSession(ctx context.Context, session Session, dest ssh.Destination, endpoint string, verbose bool) error {
	if !session.valid() {
		return errIncompleteSession
	}
	file, lock, err := lockSession()
	if err != nil {
		return err
	}
	defer lock.Close()

	if err := ctx.Err(); err != nil {
		return err
	}
	dir := filepath.Dir(file.Path)
	if err := SetupClientKeys(dir); err != nil {
		return err
	}
	if err := Start(ctx, dir, dest, endpoint, verbose); err != nil {
		return err
	}
	if err := file.Save(session); err != nil {
		saveErr := fmt.Errorf("save VPN session %s: %w", file.Path, err)
		if cleanupErr := Stop(verbose); cleanupErr != nil {
			return errors.Join(saveErr, fmt.Errorf("roll back VPN routing: %w", cleanupErr))
		}
		return saveErr
	}
	return nil
}

// StopSession restores local routing and clears the session record. It also
// restores routing when the record is absent or unreadable.
func StopSession(verbose bool) error {
	file, lock, err := lockSession()
	if err != nil {
		return errors.Join(err, Stop(verbose))
	}
	defer lock.Close()

	return stopSession(file.Path, verbose)
}

// StopSessionFor restores local routing only when the record identifies the
// given instance. A missing record or a different instance requires no action.
func StopSessionFor(session Session, verbose bool) error {
	if !session.valid() {
		return errIncompleteSession
	}
	file, lock, err := lockSession()
	if err != nil {
		return err
	}
	defer lock.Close()

	var active Session
	if err := config.ReadJSON(file.Path, &active); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("load VPN session: %w", err)
	}
	if !active.valid() {
		return fmt.Errorf("read %s: %w", file.Path, errIncompleteSession)
	}
	if active != session {
		return nil
	}
	return stopSession(file.Path, verbose)
}

func (s Session) valid() bool {
	return s.ProviderID != "" && s.Region != "" && s.InstanceID != ""
}

func stopSession(path string, verbose bool) error {
	if err := Stop(verbose); err != nil {
		return err
	}
	if err := syscall.Unlink(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return &os.PathError{Op: "remove VPN session", Path: path, Err: err}
	}
	return nil
}

func lockSession() (config.File[Session], *os.File, error) {
	var file config.File[Session]
	dir, err := config.Dir()
	if err != nil {
		return file, nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return file, nil, err
	}
	file.Path = filepath.Join(dir, sessionFileName)
	// Use a separate lock from config.File.Save to cover routing and the
	// record together without blocking other configuration updates.
	lock, err := os.OpenFile(file.Path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return file, nil, err
	}
	for {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			lock.Close()
			return file, nil, fmt.Errorf("lock VPN session %s: %w", file.Path, err)
		}
		return file, lock, nil
	}
}
