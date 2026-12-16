/* Copyright © 2022-2024,2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"fmt"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/vpn"
)

func (c *cli) terminateMain(args []string) error {
	f := c.flagSet("spotsh terminate")
	id := f.String("instance-id", "", "ID of the shell to terminate")
	if err := f.Parse(args); err != nil {
		return err
	}

	instance, region, err := c.selectInstance(spotsh.InstanceID(*id), false)
	if err != nil {
		return err
	}
	if err := c.ctx.Err(); err != nil {
		return err
	}
	session := vpn.Session{ProviderID: c.backend.Provider.ID(), Region: region, InstanceID: instance.ID()}
	if err := vpn.StopSessionFor(session, false); err != nil {
		return fmt.Errorf("restore local VPN routing before terminating instance %s: %w", instance.ID(), err)
	}
	return instance.Terminate(c.ctx)
}

func (c *cli) imageMain(args []string) error {
	f := c.flagSet("spotsh image")
	name := f.String("name", "", "Name of the new image")
	desc := f.String("desc", "", "Description of the new image")
	id := f.String("instance-id", "", "ID of the shell to capture")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *name == "" {
		return errMissingImageName
	}

	instance, _, err := c.selectInstance(spotsh.InstanceID(*id), false)
	if err != nil {
		return err
	}
	image, err := instance.CreateImage(c.ctx, *name, *desc)
	if err != nil {
		return fmt.Errorf("create image from instance %s: %w", instance.ID(), err)
	}

	_, err = fmt.Fprintf(c.out, "Created image %s from instance %s\n", image.ID(), instance.ID())
	return err
}
