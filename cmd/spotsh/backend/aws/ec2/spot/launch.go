/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/feature/ec2/imds"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider"
	"github.com/mikeb26/spotsh/provider/aws/ec2"
	ec2spot "github.com/mikeb26/spotsh/provider/aws/ec2/spot"
)

func bindSpotLaunchFlags(f *flag.FlagSet, opts *spotsh.InstanceLaunchOptions, region provider.RegionID) (provider.LaunchArgs, func() error) {
	args := &ec2spot.LaunchArgs{}
	amiID := f.String("ami", "", "Amazon Machine Image ID (alias for --image)")
	f.StringVar(&args.AmiName, "ami-name", "", "Name of an Amazon Machine Image")
	f.StringVar(&args.User, "user", "", "SSH username for a custom AMI (defaults to its login user tag)")
	f.StringVar(&args.KeyPair, "key", "", "EC2 key pair (generated for the launch region when unset)")
	f.StringVar(&args.SecurityGroupId, "sgid", "", "Security group ID (uses the default VPC's default group when unset)")
	f.StringVar(&args.AttachRoleName, "role", "", "IAM role to attach to the instance")
	f.StringVar(&args.InitCmd, "initcmd", "", "Initial command to run in the instance")
	f.Func("azs", "Comma-separated availability zones (uses all zones with Spot prices when unset)", func(raw string) error {
		args.AzNames = string2StringSlice(raw)
		return nil
	})
	f.Func("types", "Comma-separated EC2 instance types", func(raw string) error {
		args.InstanceTypes = string2iTypeSlice(raw)
		return nil
	})
	f.StringVar(&args.MaxSpotPrice, "spotprice", "", "Maximum spot price to pay")

	printUsage := f.Usage
	f.Usage = func() {
		setSpotLaunchHelpDefaults(f, region)
		printUsage()
		fmt.Fprintln(f.Output(), "Omitted or empty values for --key, --sgid, --types, and --spotprice use the effective defaults.")
	}

	return args, func() error {
		if *amiID != "" {
			if opts.ImageID != "" && opts.ImageID != spotsh.ImageID(*amiID) {
				return ErrConflictingImageAliases
			}
			opts.ImageID = spotsh.ImageID(*amiID)
		}
		if opts.ImageID != "" && args.AmiName != "" {
			return ErrConflictingAMIFlags
		}
		if opts.ImageID != "" || args.AmiName != "" {
			explicitOS := false
			f.Visit(func(option *flag.Flag) {
				if option.Name == "os" {
					explicitOS = true
				}
			})
			if explicitOS {
				return ErrConflictingOSAndAMIFlags
			}
			// An OS preference for default image selection does not describe a custom AMI.
			opts.OS = spotsh.OsNone
		} else if args.User != "" {
			return ErrUnexpectedUserFlag
		}
		return nil
	}
}

func setSpotLaunchHelpDefaults(f *flag.FlagSet, region provider.RegionID) {
	if region == "" {
		region, _ = ec2spot.New().SavedRegion()
	}
	if region == "" {
		// Read local SDK settings without resolving credentials or contacting IMDS.
		cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
			awsconfig.WithCredentialsProvider(aws.AnonymousCredentials{}),
			awsconfig.WithDefaultsMode(aws.DefaultsModeStandard),
			awsconfig.WithEC2IMDSClientEnableState(imds.ClientDisabled))
		if err == nil {
			region = provider.RegionID(cfg.Region)
		}
	}

	defaults, err := ec2spot.LocalLaunchDefaults(region)
	if err != nil {
		defaults.InstanceTypes = ec2spot.DefaultInstanceTypes
		defaults.MaxSpotPrice = ec2spot.DefaultMaxSpotPrice
	}
	if defaults.KeyPair == "" && region != "" && region != "all" {
		defaults.KeyPair = ec2.GetDefaultKeyName(aws.Config{Region: string(region)})
	}
	types := make([]string, 0, len(defaults.InstanceTypes))
	for _, instanceType := range defaults.InstanceTypes {
		types = append(types, string(instanceType))
	}
	f.Lookup("key").DefValue = defaults.KeyPair
	f.Lookup("sgid").DefValue = defaults.SecurityGroupId
	f.Lookup("types").DefValue = strings.Join(types, ",")
	f.Lookup("spotprice").DefValue = defaults.MaxSpotPrice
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
