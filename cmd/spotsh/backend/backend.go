/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */

// Package backend pairs compute providers with their CLI flags.
package backend

import (
	"flag"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider"
)

// LaunchFlagBinder returns per-call arguments and optional validation
// that can inspect the parsed flags and shared options.
type LaunchFlagBinder func(*flag.FlagSet, *spotsh.InstanceLaunchOptions, provider.RegionID) (provider.LaunchArgs, func() error)

// ListFlagBinder returns a function that applies --all after parsing.
type ListFlagBinder func(*flag.FlagSet) func(all bool) provider.ListArgs

// PriceFlagBinder binds provider-specific options for one pricing report.
type PriceFlagBinder func(*flag.FlagSet) provider.PriceArgs

// Backend pairs a provider with the flags it adds to the shared commands.
type Backend struct {
	Provider        provider.Provider
	BindLaunchFlags LaunchFlagBinder
	BindListFlags   ListFlagBinder
	BindPriceFlags  PriceFlagBinder
}
