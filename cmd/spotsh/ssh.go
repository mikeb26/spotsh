/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider/aws/ec2/spot"
	"github.com/mikeb26/spotsh/ssh"
)

func (c *cli) sshMain(args []string) error {
	return c.sshCommon(false, args)
}

func (c *cli) scpMain(args []string) error {
	dest, args, err := c.prepareDestination("spotsh scp", false, args)
	if err != nil {
		return err
	}

	if err := ssh.ExecSCP(dest, args, os.Stdout); err != nil {
		return fmt.Errorf("failed to exec scp: %w", err)
	}

	return nil
}

func (c *cli) prepareDestination(cmdName string, canLaunch bool, args []string) (ssh.Destination, []string, error) {
	id, args, err := c.parseInstanceArgs(cmdName, args)
	if err != nil {
		return ssh.Destination{}, nil, err
	}
	awsCfg, err := c.legacyAWSConfig(false, true)
	if err != nil {
		return ssh.Destination{}, nil, err
	}
	selectedInstance, err := selectShell(awsCfg, canLaunch, id)
	if err != nil {
		return ssh.Destination{}, nil, err
	}
	dest, err := spot.PrepareInstanceSSH(context.Background(), awsCfg, spotsh.InstanceID(selectedInstance.InstanceId))
	return dest, args, err
}

func (c *cli) sshCommon(canLaunch bool, args []string) error {
	dest, args, err := c.prepareDestination("spotsh ssh", canLaunch, args)
	if err != nil {
		return err
	}
	if err := ssh.Exec(dest, args, os.Stderr); err != nil {
		return fmt.Errorf("failed to exec ssh: %w", err)
	}
	return nil
}
