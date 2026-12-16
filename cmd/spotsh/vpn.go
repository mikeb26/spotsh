/* Copyright © 2022-2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/vpn"
)

func (c *cli) vpnMain(args []string) error {
	instanceID, action, verbose, err := parseVpnArgs(args, c.errOut)
	if err != nil {
		return err
	}
	if action == "stop" {
		return vpn.StopSession(verbose)
	}
	if err := c.selectBackend(); err != nil {
		return err
	}

	instance, region, err := c.selectInstance(spotsh.InstanceID(instanceID), false)
	if err != nil {
		return err
	}
	endpoint, err := instance.PrepareUDP(c.ctx, vpn.WireGuardPort)
	if err != nil {
		return fmt.Errorf("prepare WireGuard endpoint for instance %s: %w", instance.ID(), err)
	}
	dest, err := instance.PrepareSSH(c.ctx)
	if err != nil {
		return fmt.Errorf("prepare SSH for VPN on instance %s: %w", instance.ID(), err)
	}
	session := vpn.Session{ProviderID: c.backend.Provider.ID(), Region: region, InstanceID: instance.ID()}
	return vpn.StartSession(c.ctx, session, dest, endpoint, verbose)
}

// parseVpnArgs accepts flags on either side of the start/stop action.
func parseVpnArgs(args []string, output io.Writer) (instanceID, action string, verbose bool, err error) {
	f := flag.NewFlagSet("spotsh vpn", flag.ContinueOnError)
	f.SetOutput(output)
	f.StringVar(&instanceID, "instance-id", "", "ID of the shell for vpn start")
	f.BoolVar(&verbose, "v", false, "Show verbose VPN diagnostics")
	if err = f.Parse(args); err != nil {
		return
	}
	args = f.Args()
	if len(args) == 0 || (!strings.EqualFold(args[0], "start") && !strings.EqualFold(args[0], "stop")) {
		err = errMissingVPNAction
		return
	}
	action = strings.ToLower(args[0])
	if err = f.Parse(args[1:]); err != nil {
		return
	}
	if len(f.Args()) != 0 {
		err = fmt.Errorf("unexpected VPN arguments: %s", strings.Join(f.Args(), " "))
	}
	return
}
