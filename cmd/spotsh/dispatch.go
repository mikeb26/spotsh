/* Copyright © 2022-2024,2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"context"
	_ "embed"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
)

var subCommandTab = map[string]func(awsCfg aws.Config, args []string) error{
	"help":      helpMain,
	"info":      infoMain,
	"ls":        infoMain, // alias for info
	"launch":    launchMain,
	"scp":       scpMain,
	"image":     imageMain,
	"ssh":       sshMain,
	"vpn":       vpnMain,
	"terminate": terminateMain,
	"version":   versionMain,
	"upgrade":   upgradeMain,
	"config":    configMain,
	"price":     priceMain,
}

//go:embed help.txt
var helpText string

func helpMain(awsCfg aws.Config, args []string) error {
	fmt.Print(helpText)

	return nil
}

//go:embed version.txt
var versionText string

const DevVersionText = "v0.devbuild"

func versionMain(awsCfg aws.Config, args []string) error {
	fmt.Printf("spotsh-%v\n", versionText)

	return nil
}

func main() {
	ctx := context.Background()
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(1)
	}

	var region string
	f := flag.NewFlagSet("spotsh", flag.ContinueOnError)
	f.StringVar(&region, "region", awsCfg.Region, "AWS region; e.g. us-east-2")

	var args []string
	if len(os.Args) > 1 {
		args = os.Args[1:]
	}
	err = f.Parse(args)
	if err != nil {
		helpMain(awsCfg, args)
		os.Exit(1)
	}
	args = f.Args()

	if region != awsCfg.Region {
		awsCfg, err = awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(region))
		if err != nil {
			fmt.Fprintf(os.Stderr, "%v\n", err)
			os.Exit(1)
		}
	}
	subCommandName := ""
	if len(args) > 0 {
		subCommandName = args[0]
	}
	exitStatus := 0

	if len(args) > 1 {
		args = args[1:]
	}

	// Do not contact the release server before VPN stop restores local routing.
	isVpnStop := false
	if subCommandName == "vpn" {
		_, vpnAction, _, vpnArgsErr := parseVpnArgs(args, io.Discard)
		isVpnStop = vpnArgsErr == nil && vpnAction == "stop"
	}
	if subCommandName != "upgrade" && !isVpnStop {
		checkAndPrintUpgradeWarning()
	}
	if subCommandName == "" {
		err = sshCommon(awsCfg, true, args)
	} else {
		subCommand, ok := subCommandTab[subCommandName]
		if !ok {
			subCommand = helpMain
			exitStatus = 1
		}
		err = subCommand(awsCfg, args)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		exitStatus = 1
	}

	os.Exit(exitStatus)

}
