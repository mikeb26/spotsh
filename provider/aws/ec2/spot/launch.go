/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider"
	providerec2 "github.com/mikeb26/spotsh/provider/aws/ec2"
)

var _ provider.Provider = (*Provider)(nil)

type launchMode int

const (
	typedLaunch launchMode = iota
	legacyLaunch
)

// Launch provisions one Spot instance in region. The returned instance can
// prepare its SSH destination separately when it is ready.
func (p *Provider) Launch(ctx context.Context, region provider.RegionID, opts spotsh.InstanceLaunchOptions, args provider.LaunchArgs) (spotsh.Instance, error) {
	var overrides *LaunchArgs
	if args != nil {
		var ok bool
		overrides, ok = args.(*LaunchArgs)
		if !ok {
			return nil, fmt.Errorf("EC2 Spot launch requires *spot.LaunchArgs, got %T", args)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if overrides != nil {
		if opts.ImageID != "" && overrides.AmiName != "" {
			return nil, errConflictingAMI
		}
		if opts.ImageID == "" && overrides.AmiName == "" && overrides.User != "" {
			return nil, errLoginOverride
		}
	}
	saved, err := p.loadSettings()
	if err != nil {
		return nil, err
	}
	launchArgs := saved.launchDefaults(region)
	launchArgs.Os = opts.OS
	launchArgs.AmiId = string(opts.ImageID)
	if overrides != nil {
		launchArgs.AmiName = overrides.AmiName
		launchArgs.KeyPair = cmp.Or(overrides.KeyPair, launchArgs.KeyPair)
		launchArgs.SecurityGroupId = cmp.Or(overrides.SecurityGroupId, launchArgs.SecurityGroupId)
		launchArgs.AttachRoleName = overrides.AttachRoleName
		launchArgs.InitCmd = overrides.InitCmd
		launchArgs.AzNames = slices.Clone(overrides.AzNames)
		if len(overrides.InstanceTypes) > 0 {
			launchArgs.InstanceTypes = slices.Clone(overrides.InstanceTypes)
		}
		launchArgs.MaxSpotPrice = cmp.Or(overrides.MaxSpotPrice, launchArgs.MaxSpotPrice)
		launchArgs.RootVolSizeInGiB = cmp.Or(overrides.RootVolSizeInGiB, launchArgs.RootVolSizeInGiB)
		launchArgs.User = overrides.User
	}

	cfg, err := regionalConfig(ctx, region)
	if err != nil {
		return nil, err
	}
	client := ec2.NewFromConfig(cfg)
	result, err := launchEC2Instance(ctx, cfg, client, &launchArgs, launchArgs.KeyPair, typedLaunch)
	if err != nil {
		return nil, fmt.Errorf("launch EC2 Spot instance in %s: %w", region, err)
	}
	return &instance{cfg: cfg, description: types.Instance{
		InstanceId:   aws.String(result.InstanceId),
		ImageId:      aws.String(result.ImageId),
		State:        &types.InstanceState{Name: types.InstanceStateNamePending},
		InstanceType: result.InstanceType,
	}}, nil
}

// prepareLaunchImage resolves the root device and login independently of image inventory.
func prepareLaunchImage(ctx context.Context, cfg aws.Config, client *ec2.Client, args *LaunchEc2SpotArgs, result *LaunchEc2SpotResult, mode launchMode) (string, error) {
	imageID, user := args.AmiId, args.User
	typedExplicitImage := mode == typedLaunch && (imageID != "" || args.AmiName != "")
	os := args.Os
	if args.AmiName != "" {
		if imageID != "" {
			return "", errConflictingAMI
		}
		var err error
		imageID, err = providerec2.AmiIDFromName(ctx, client, args.AmiName)
		if err != nil {
			return "", err
		}
	} else if imageID == "" {
		if os == spotsh.OsNone {
			os = providerec2.DefaultOperatingSystem
			args.Os = os
		}
		var err error
		imageID, user, err = providerec2.GetLatestAmi(ctx, cfg, os)
		if err != nil {
			return "", err
		}
	}
	image, err := providerec2.DescribeImage(ctx, client, imageID)
	if err != nil {
		return "", fmt.Errorf("describe launch AMI %q: %w", imageID, err)
	}
	if image.State != types.ImageStateAvailable && (typedExplicitImage || image.State != "") {
		return "", fmt.Errorf("launch AMI %q has state %q, expected available", imageID, image.State)
	}
	if typedExplicitImage {
		if user == "" {
			user = providerec2.AmiLoginUser(image.Tags)
		}
		if user == "" {
			return "", fmt.Errorf("launch AMI %q has no login user tag, specify a login user", imageID)
		}
		for _, tag := range image.Tags {
			if aws.ToString(tag.Key) == providerec2.DefaultTagPrefix+"."+providerec2.OsTagSuffix {
				if taggedOS := spotsh.OsFromString(aws.ToString(tag.Value)); taggedOS > spotsh.OsNone && taggedOS < spotsh.OsInvalid {
					os = taggedOS
				}
				break
			}
		}
		if os >= spotsh.OsInvalid {
			os = spotsh.OsNone
		}
	}
	rootDevice := aws.ToString(image.RootDeviceName)
	if rootDevice == "" {
		return "", fmt.Errorf("launch AMI %q has no root device", imageID)
	}
	result.ImageId, result.User, result.Os = imageID, user, os
	return rootDevice, nil
}
