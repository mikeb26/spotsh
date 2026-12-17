/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"fmt"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/ssh"
)

func (c *cli) sshMain(args []string) error {
	f := c.flagSet("spotsh ssh")
	id := f.String("instance-id", "", "ID of the shell to connect to")
	user := f.String("user", "", "SSH login user (defaults to the backend's user)")
	if err := f.Parse(args); err != nil {
		return err
	}
	return c.connectSSH(spotsh.InstanceID(*id), *user, f.Args(), false)
}

func (c *cli) connectSSH(id spotsh.InstanceID, user string, command []string, autoLaunch bool) error {
	dest, err := c.prepareDestination(id, autoLaunch)
	if err != nil {
		return err
	}
	if user != "" {
		dest.User = user
	}
	if err := ssh.Exec(dest, command, c.errOut); err != nil {
		return fmt.Errorf("failed to exec ssh: %w", err)
	}
	return nil
}

func (c *cli) scpMain(args []string) error {
	f := c.flagSet("spotsh scp")
	id := f.String("instance-id", "", "ID of the shell to copy files to or from")
	if err := f.Parse(args); err != nil {
		return err
	}

	dest, err := c.prepareDestination(spotsh.InstanceID(*id), false)
	if err != nil {
		return err
	}
	if err := ssh.ExecSCP(dest, f.Args(), c.errOut); err != nil {
		return fmt.Errorf("failed to exec scp: %w", err)
	}
	return nil
}

func (c *cli) prepareDestination(id spotsh.InstanceID, autoLaunch bool) (ssh.Destination, error) {
	instance, _, err := c.selectInstance(id, autoLaunch)
	if err != nil {
		return ssh.Destination{}, err
	}
	if err := c.ctx.Err(); err != nil {
		return ssh.Destination{}, err
	}
	dest, err := instance.PrepareSSH(c.ctx)
	if err != nil {
		return ssh.Destination{}, err
	}
	return dest, c.ctx.Err()
}
