/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"flag"

	"github.com/mikeb26/spotsh/provider/aws/ec2/spot"
)

// launchFlags holds the legacy launch inputs while region-specific defaults are deferred.
type launchFlags struct {
	spot.LaunchEc2SpotArgs
	osName, azList, typeList         string
	keyPair, securityGroup, maxPrice string
}

func (c *cli) launchFlagSet(values *launchFlags) *flag.FlagSet {
	f := c.flagSet("spotsh launch")
	f.StringVar(&values.osName, "os", "", "Operating system (for example, amzn2)")
	c.backend.bindLaunchFlags(f, values)
	return f
}

func bindSpotLaunchFlags(f *flag.FlagSet, values *launchFlags) {
	f.StringVar(&values.AmiId, "ami", "", "Amazon Machine Image ID")
	f.StringVar(&values.AmiName, "ami-name", "", "Name of an Amazon Machine Image")
	f.StringVar(&values.User, "user", "", "Username to SSH as")
	f.StringVar(&values.keyPair, "key", "", "EC2 key pair")
	f.StringVar(&values.securityGroup, "sgid", "", "Security group ID")
	f.StringVar(&values.AttachRoleName, "role", "", "IAM role to attach to the instance")
	f.StringVar(&values.InitCmd, "initcmd", "", "Initial command to run in the instance")
	f.StringVar(&values.azList, "azs", "", "Comma-separated availability zones to launch in")
	f.StringVar(&values.typeList, "types", "", "Comma-separated EC2 instance types")
	f.StringVar(&values.maxPrice, "spotprice", "", "Maximum spot price to pay")
}
