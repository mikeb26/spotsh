/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider"
	"github.com/mikeb26/spotsh/provider/aws/ec2"
	"github.com/mikeb26/spotsh/provider/aws/ec2/spot"
)

func (c *cli) launchMain(args []string) error {
	var flags launchFlags
	f := c.launchFlagSet(&flags)
	if err := f.Parse(args); err != nil {
		return err
	}

	usesAMI := flags.AmiId != "" || flags.AmiName != ""
	if flags.AmiId != "" && flags.AmiName != "" {
		return errConflictingAMIFlags
	}
	if usesAMI && flags.osName != "" {
		return errConflictingOSAndAMIFlags
	}
	if !usesAMI && flags.User != "" {
		return errUnexpectedUserFlag
	}
	if flags.osName != "" {
		flags.Os = spotsh.OsFromString(flags.osName)
		if flags.Os == spotsh.OsInvalid {
			var message strings.Builder
			fmt.Fprintf(&message, "unrecognized OS '%v'. Known OS are below:\n", flags.osName)
			for _, known := range flags.Os.Values() {
				fmt.Fprintf(&message, "\t%v\n", known.String())
			}
			return errors.New(message.String())
		}
	}

	awsCfg, err := c.legacyAWSConfig(false, true)
	if err != nil {
		return err
	}
	defaults, err := newLaunchArgsFromSettings(provider.RegionID(awsCfg.Region))
	if err != nil {
		return err
	}

	launchArgs := &flags.LaunchEc2SpotArgs
	if flags.osName == "" {
		launchArgs.Os = defaults.Os
	}
	launchArgs.RootVolSizeInGiB = defaults.RootVolSizeInGiB
	launchArgs.KeyPair = defaults.KeyPair
	launchArgs.SecurityGroupId = defaults.SecurityGroupId
	launchArgs.InstanceTypes = defaults.InstanceTypes
	launchArgs.MaxSpotPrice = defaults.MaxSpotPrice
	f.Visit(func(option *flag.Flag) {
		switch option.Name {
		case "key":
			launchArgs.KeyPair = flags.keyPair
		case "sgid":
			launchArgs.SecurityGroupId = flags.securityGroup
		case "types":
			launchArgs.InstanceTypes = string2iTypeSlice(flags.typeList)
		case "spotprice":
			launchArgs.MaxSpotPrice = flags.maxPrice
		}
	})
	launchArgs.AzNames = string2StringSlice(flags.azList)
	if usesAMI && launchArgs.User == "" {
		amiUser, err := ec2.GetAmiUser(awsCfg, launchArgs.AmiId, launchArgs.AmiName)
		if err != nil || amiUser == "" {
			return errMissingAMIUserFlag
		}
		launchArgs.User = amiUser
	}

	launchResult, err := spot.LaunchEc2Spot(c.ctx, awsCfg, launchArgs)
	if err != nil {
		return err
	}
	fmt.Printf("Launched %v (%v@%v)\n", launchResult.InstanceId, launchResult.User, launchResult.PublicIp)
	return nil
}

func string2iTypeSlice(iTypeList string) []types.InstanceType {
	iTypes := make([]types.InstanceType, 0)

	for _, iType := range strings.Split(iTypeList, ",") {
		if iType == "" {
			continue
		}
		iTypes = append(iTypes, types.InstanceType(iType))
	}

	return iTypes
}

func string2StringSlice(strList string) []string {
	strs := make([]string, 0)

	for _, str := range strings.Split(strList, ",") {
		str = strings.TrimSpace(str)
		if str == "" {
			continue
		}
		strs = append(strs, str)
	}

	return strs
}
