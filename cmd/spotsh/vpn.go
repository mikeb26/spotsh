/* Copyright © 2022-2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/internal/config"
	"github.com/mikeb26/spotsh/provider/aws/ec2"
	"github.com/mikeb26/spotsh/provider/aws/ec2/spot"
	"github.com/mikeb26/spotsh/vpn"
)

const vpnTagTimeout = 30 * time.Second

func (c *cli) vpnMain(args []string) error {
	instanceID, action, verbose, err := parseVpnArgs(args, c.errOut)
	if err != nil {
		return err
	}
	// Restore local connectivity before any instance lookup or other AWS call.
	if action == "stop" {
		if err := vpn.Stop(verbose); err != nil {
			return err
		}
	}
	awsCfg, err := c.legacyAWSConfig(false, action != "stop")
	if err != nil {
		if action == "stop" {
			return fmt.Errorf("VPN client stopped locally, but AWS setup failed (tag not updated): %w", err)
		}
		return err
	}
	fmt.Fprintf(c.errOut, "Selecting or launching spot instance...\n")
	selectedResult, err := selectOrLaunch(awsCfg, false, instanceID)
	if err != nil {
		if action == "stop" {
			return fmt.Errorf("VPN client stopped locally, but instance lookup failed (tag not updated): %w", err)
		}
		return err
	}

	if selectedResult.Os != spotsh.AmazonLinux2023 &&
		selectedResult.Os != spotsh.AmazonLinux2023Min {
		return errVPNUnsupportedOS
	}

	if action == "start" {
		fmt.Fprintf(os.Stderr, "Checking or adding WireGuard UDP ingress rule for security group id %v...\n",
			selectedResult.SgId)
		err = ec2.CheckOrAddVpnIngressRule(awsCfg, selectedResult.SgId)
		if err != nil {
			return fmt.Errorf("Failed to add WireGuard ingress rule: %w", err)
		}

		err = startVpn(awsCfg, selectedResult, verbose)
		if err != nil {
			return err
		}
	} else {
		err = updateVpnTag(awsCfg, selectedResult, "false", verbose)
		if err != nil {
			return fmt.Errorf("VPN client stopped, but failed to update instance's vpn tag: %w", err)
		}
	}

	return nil
}

// parseVpnArgs accepts flags on either side of the start/stop action.
func parseVpnArgs(args []string, output io.Writer) (instanceID, action string, verbose bool, err error) {
	f := flag.NewFlagSet("spotsh vpn", flag.ContinueOnError)
	f.SetOutput(output)
	f.StringVar(&instanceID, "instance-id", "", "EC2 instance id")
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

func startVpn(awsCfg aws.Config, selectedResult *spot.LaunchEc2SpotResult, verbose bool) error {
	configDir, err := config.Dir()
	if err != nil {
		return fmt.Errorf("Failed to find vpn client key: %w", err)
	}
	endpoint := net.JoinHostPort(selectedResult.PublicIp, strconv.Itoa(vpn.WireGuardPort))
	if err := vpn.Start(context.Background(), configDir, selectedResult.SSHDestination(), endpoint, verbose); err != nil {
		return err
	}

	err = updateVpnTag(awsCfg, selectedResult, "true", verbose)
	if err != nil {
		fmt.Fprintf(os.Stderr, "VPN tag update failed; rolling back local routing...\n")
		if cleanupErr := vpn.Stop(verbose); cleanupErr != nil {
			return fmt.Errorf("VPN tag update failed: %w; local cleanup also failed: %v", err, cleanupErr)
		}
		return fmt.Errorf("VPN tag update failed; local VPN stopped (tag state may be uncertain): %w", err)
	}
	if verbose {
		fmt.Fprintf(os.Stderr, "VPN client started and instance tag updated.\n")
	}

	return nil
}

func stopVpnClient(awsCfg aws.Config, selectedResult *spot.LaunchEc2SpotResult) error {
	if err := vpn.Stop(false); err != nil {
		return err
	}
	if err := updateVpnTag(awsCfg, selectedResult, "false", false); err != nil {
		return fmt.Errorf("VPN client stopped, but failed to update instance's vpn tag: %w", err)
	}
	return nil
}

func updateVpnTag(awsCfg aws.Config, selectedResult *spot.LaunchEc2SpotResult, value string, verbose bool) error {
	if verbose {
		fmt.Fprintf(os.Stderr, "Updating instance VPN tag to %s (timeout %s)...\n", value, vpnTagTimeout)
	}
	ctx, cancel := context.WithTimeout(context.Background(), vpnTagTimeout)
	defer cancel()
	return spot.UpdateTagContext(ctx, awsCfg, selectedResult.InstanceId,
		ec2.DefaultTagPrefix+"."+ec2.VpnTagSuffix, value)
}
