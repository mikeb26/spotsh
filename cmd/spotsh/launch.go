/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"flag"
	"fmt"
	"strings"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/internal/config"
	"github.com/mikeb26/spotsh/provider"
)

func (c *cli) launchFlagSet(opts *spotsh.InstanceLaunchOptions) (*flag.FlagSet, *string, provider.LaunchArgs, func() error) {
	f := c.flagSet("spotsh launch")
	osName := f.String("os", "", "Operating system (for example, amzn2)")
	f.Func("image", "Source image ID", func(raw string) error {
		opts.ImageID = spotsh.ImageID(raw)
		return nil
	})
	f.Usage = func() {
		if settings, err := loadLaunchSettings(); err == nil {
			if os := settings.OperatingSystem(); os != spotsh.OsInvalid {
				f.Lookup("os").DefValue = os.String()
			}
		}
		fmt.Fprintf(f.Output(), "Usage of %s:\n", f.Name())
		f.PrintDefaults()
	}
	var overrides provider.LaunchArgs
	var validate func() error
	if c.backend.BindLaunchFlags != nil {
		overrides, validate = c.backend.BindLaunchFlags(f, opts, c.region)
	}
	return f, osName, overrides, validate
}

func (c *cli) launchMain(args []string) error {
	var opts spotsh.InstanceLaunchOptions
	f, osName, overrides, validate := c.launchFlagSet(&opts)
	if err := f.Parse(args); err != nil {
		return err
	}

	global, err := loadLaunchSettings()
	if err != nil {
		return err
	}
	opts.OS = global.OperatingSystem()
	if *osName != "" {
		opts.OS = spotsh.OsFromString(*osName)
	}
	if validate != nil {
		if err := validate(); err != nil {
			return err
		}
	}
	if opts.OS == spotsh.OsInvalid {
		if *osName == "" {
			return fmt.Errorf("unrecognized default OS %q", global.DefaultOS)
		}
		var known []string
		for _, os := range opts.OS.Values() {
			known = append(known, os.String())
		}
		return fmt.Errorf("unrecognized OS %q, supported values are %s", *osName, strings.Join(known, ", "))
	}

	if c.region == "all" {
		return errAggregateRegion
	}
	region, err := c.backend.Provider.ResolveRegion(c.ctx, c.region)
	if err != nil {
		return err
	}
	if c.checkUpgrade != nil {
		c.checkUpgrade()
	}
	instance, err := c.backend.Provider.Launch(c.ctx, region, opts, overrides)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(c.out, "Launched %s\n", instance.ID())
	return err
}

func loadLaunchSettings() (config.Settings, error) {
	file, err := config.GlobalFile()
	if err != nil {
		return config.Settings{}, err
	}
	return file.Load()
}
