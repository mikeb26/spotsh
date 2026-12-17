/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"flag"
	"fmt"
	"io"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/cmd/spotsh/backend"
	"github.com/mikeb26/spotsh/provider"
	lambdamicrovm "github.com/mikeb26/spotsh/provider/aws/lambda/microvm"
)

// ID is the provider ID used for CLI selection.
const ID = lambdamicrovm.ID

// New pairs the Lambda MicroVM provider with its CLI flags and progress output.
func New(progress io.Writer) backend.Backend {
	return backend.Backend{
		Provider:        lambdamicrovm.New().WithProgress(progress),
		BindLaunchFlags: bindLaunchFlags,
	}
}

func bindLaunchFlags(f *flag.FlagSet, _ *spotsh.InstanceLaunchOptions, _ provider.RegionID) (provider.LaunchArgs, func() error) {
	args := lambdamicrovm.NewLaunchArgs()
	f.StringVar(&args.ImageArchive, "image-archive", "", "Build a MicroVM image from a local Dockerfile `ZIP` archive")

	printUsage := f.Usage
	f.Usage = func() {
		printUsage()
		fmt.Fprintln(f.Output(), "The MicroVM image determines the guest OS. The built-in recipe uses Amazon Linux 2023.")
	}

	return args, func() error {
		return validateLaunchFlags(f, args)
	}
}

func validateLaunchFlags(f *flag.FlagSet, args *lambdamicrovm.LaunchArgs) error {
	var image, archive bool
	f.Visit(func(option *flag.Flag) {
		image = image || option.Name == "image"
		archive = archive || option.Name == "image-archive"
	})
	if archive && args.ImageArchive == "" {
		return errEmptyImageArchive
	}
	if archive && image {
		return errConflictingLaunchImage
	}
	return nil
}
