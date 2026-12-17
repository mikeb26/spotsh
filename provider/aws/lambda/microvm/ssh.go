/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"context"
	"fmt"
	"github.com/mikeb26/spotsh/ssh"
	"os"
	"os/exec"
	"path/filepath"
)

// ProxyCommand is the standalone helper used by OpenSSH.
const ProxyCommand = "microvm-ssh-proxy"

func proxyPath() (string, error) {
	if exe, err := os.Executable(); err == nil {
		if path, err := exec.LookPath(filepath.Join(filepath.Dir(exe), ProxyCommand)); err == nil {
			return path, nil
		}
	}
	path, err := exec.LookPath(ProxyCommand)
	if err != nil {
		return "", fmt.Errorf("install %s alongside the executable or on PATH: %w", ProxyCommand, err)
	}
	return path, nil
}

// PrepareSSH supplies the logical host and local helper for a managed MicroVM.
func (inst *Instance) PrepareSSH(ctx context.Context) (ssh.Destination, error) {
	if err := ctx.Err(); err != nil {
		return ssh.Destination{}, err
	}
	dir, err := managedInstanceDir(inst.region, inst.id)
	if err != nil {
		return ssh.Destination{}, err
	}
	identity := filepath.Join(dir, "identity")
	info, err := os.Stat(identity)
	if err != nil {
		return ssh.Destination{}, fmt.Errorf("open SSH identity for %q: %w", inst.id, err)
	}
	if !info.Mode().IsRegular() {
		return ssh.Destination{}, fmt.Errorf("open SSH identity for %q: %w", inst.id, errInvalidSSHIdentity)
	}
	helper, err := proxyPath()
	if err != nil {
		return ssh.Destination{}, err
	}
	return ssh.Destination{
		Host:         string(inst.id),
		User:         "ec2-user",
		IdentityFile: identity,
		Options:      []string{"IdentitiesOnly=yes", "StrictHostKeyChecking=accept-new"},
		ProxyCommand: []string{helper, string(inst.region), string(inst.id)},
	}, nil
}
