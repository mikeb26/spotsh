/* Copyright © 2022-2024,2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"context"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/cmd/spotsh/backend"
	"github.com/mikeb26/spotsh/provider"
)

//go:embed help.txt
var helpText string

//go:embed version.txt
var versionText string

const DevVersionText = "v0.devbuild"

type cli struct {
	ctx          context.Context
	backends     []backend.Backend
	backend      backend.Backend
	backendHint  *string
	region       provider.RegionID
	in           io.Reader
	out, errOut  io.Writer
	checkUpgrade func()
}

type command struct {
	name, alias, summary string
	run                  func(*cli, []string) error
	independent          bool
}

var commands []command

func init() {
	commands = []command{
		{name: "config", summary: "Set spotsh preferences", run: (*cli).configMain, independent: true},
		{name: "help", summary: "Show this help screen", run: (*cli).helpMain},
		{name: "info", alias: "ls", summary: "Display shell inventory", run: (*cli).infoMain},
		{name: "launch", summary: "Launch a new shell", run: (*cli).launchMain},
		{name: "price", summary: "Display prices", run: (*cli).priceMain},
		{name: "ssh", summary: "Connect to an existing shell", run: (*cli).sshMain},
		{name: "scp", summary: "Copy files to or from a shell", run: (*cli).scpMain},
		{name: "terminate", summary: "Terminate an existing shell", run: (*cli).terminateMain},
		{name: "upgrade", summary: "Upgrade spotsh", run: (*cli).upgradeMain, independent: true},
		{name: "version", summary: "Print the spotsh version", run: (*cli).versionMain, independent: true},
		{name: "vpn", summary: "Start or stop WireGuard VPN", run: (*cli).vpnMain, independent: true},
		{name: "image", summary: "Capture an image with --name and optional --desc", run: (*cli).imageMain},
	}
}

func (c cli) run(args []string) error {
	f := c.flagSet("spotsh")
	c.backendHint = nil
	f.Func("backend", "Compute backend ID", func(id string) error {
		c.backendHint = &id
		return nil
	})
	region := f.String("region", "", "Region, or all for info and price")
	f.Usage = func() {} // Render global help after selecting the backend.
	err := f.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		args = []string{"help"}
	} else if err != nil {
		return err
	} else {
		args = f.Args()
	}
	c.region = provider.RegionID(*region)

	if len(args) == 0 {
		if err := c.selectBackend(); err != nil {
			return err
		}
		return c.connectSSH("", "", nil, true)
	}
	name, args := args[0], args[1:]
	for _, cmd := range commands {
		if name != cmd.name && (cmd.alias == "" || name != cmd.alias) {
			continue
		}
		if !cmd.independent {
			if err := c.selectBackend(); err != nil {
				return err
			}
		}
		return cmd.run(&c, args)
	}
	if err := c.selectBackend(); err != nil {
		return err
	}
	if err := c.helpMain(nil); err != nil {
		return err
	}
	return fmt.Errorf("unknown command %q", name)
}

func (c *cli) flagSet(name string) *flag.FlagSet {
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.SetOutput(c.errOut)
	return f
}

func (c *cli) helpMain([]string) error {
	fmt.Fprint(c.out, "spotsh - Spot Shell\n\nUsage: spotsh [--backend ID] [--region REGION] [command]\n\nAvailable commands:\n")
	for _, cmd := range commands {
		label := cmd.name
		if cmd.alias != "" {
			label += ", " + cmd.alias
		}
		fmt.Fprintf(c.out, "  %-12s %s\n", label, cmd.summary)
	}
	fmt.Fprint(c.out, helpText)
	fmt.Fprintf(c.out, "\nLaunch flags for %s:\n", c.backend.Provider.ID())
	flags, _, _, _ := c.launchFlagSet(&spotsh.InstanceLaunchOptions{})
	flags.SetOutput(c.out)
	flags.PrintDefaults()
	fmt.Fprintf(c.out, "\nInventory flags for %s:\n", c.backend.Provider.ID())
	infoFlags, _ := c.infoFlagSet(&inventoryOptions{})
	infoFlags.SetOutput(c.out)
	infoFlags.PrintDefaults()
	fmt.Fprintf(c.out, "\nPrice flags for %s:\n", c.backend.Provider.ID())
	priceFlags, _, _ := c.priceFlagSet()
	priceFlags.SetOutput(c.out)
	priceFlags.PrintDefaults()
	return nil
}

func (c *cli) versionMain(args []string) error {
	if err := c.flagSet("spotsh version").Parse(args); err != nil {
		return err
	}
	_, err := fmt.Fprintf(c.out, "spotsh-%v\n", versionText)
	return err
}

func main() {
	c := cli{
		ctx:          context.Background(),
		backends:     registeredBackends(os.Stderr),
		in:           os.Stdin,
		out:          os.Stdout,
		errOut:       os.Stderr,
		checkUpgrade: checkAndPrintUpgradeWarning,
	}
	if err := c.run(os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
