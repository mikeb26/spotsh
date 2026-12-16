/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/mikeb26/spotsh"
	providerec2 "github.com/mikeb26/spotsh/provider/aws/ec2"
)

type instanceDetails struct {
	PublicIp     string
	User         string
	LocalKeyFile string
	InstanceType types.InstanceType
	CurrentPrice float64
	AzName       string
	DnsName      string
	Os           spotsh.OperatingSystem
}

func instanceReportFields(description types.Instance) instanceDetails {
	details := instanceDetails{
		PublicIp:     aws.ToString(description.PublicIpAddress),
		InstanceType: description.InstanceType,
		DnsName:      aws.ToString(description.PublicDnsName),
	}
	for _, tag := range description.Tags {
		switch aws.ToString(tag.Key) {
		case managedInstanceTag:
			details.User = aws.ToString(tag.Value)
		case providerec2.DefaultTagPrefix + "." + providerec2.OsTagSuffix:
			details.Os = spotsh.OsFromString(aws.ToString(tag.Value))
		}
	}
	if description.Placement != nil {
		details.AzName = aws.ToString(description.Placement.AvailabilityZone)
	}
	return details
}

func lookupInventoryKeys(ctx context.Context, cfg aws.Config) (providerec2.LookupKeysResult, error) {
	keys, err := providerec2.LookupKeysWithContext(ctx, cfg)
	if err != nil {
		return providerec2.LookupKeysResult{}, fmt.Errorf("look up key pairs in %s: %w", cfg.Region, err)
	}
	return keys, nil
}

func enrichInstanceKeys(ctx context.Context, cfg aws.Config, details []instanceDetails, descriptions []types.Instance) error {
	needsKeys := slices.ContainsFunc(descriptions, func(description types.Instance) bool {
		return aws.ToString(description.KeyName) != ""
	})
	if !needsKeys {
		return nil
	}
	keys, err := lookupInventoryKeys(ctx, cfg)
	if err != nil {
		return err
	}
	localFiles := make(map[string]string, len(keys.Keys))
	for _, key := range keys.Keys {
		localFiles[key.Name] = key.LocalKeyFile
	}
	for i := range details {
		details[i].LocalKeyFile = localFiles[aws.ToString(descriptions[i].KeyName)]
	}
	return nil
}

func enrichInstanceZonesAndPrices(ctx context.Context, cfg aws.Config, details []instanceDetails, descriptions []types.Instance) error {
	subnetIDs := make(map[string]struct{})
	for i, entry := range details {
		if id := aws.ToString(descriptions[i].SubnetId); entry.AzName == "" && id != "" {
			subnetIDs[id] = struct{}{}
		}
	}
	zones, subnetErr := providerec2.LookupSubnetAZs(ctx, cfg, slices.Sorted(maps.Keys(subnetIDs)))
	if subnetErr != nil {
		subnetErr = fmt.Errorf("look up subnet availability zones in %s: %w", cfg.Region, subnetErr)
	}

	instanceTypes := make(map[types.InstanceType]struct{})
	for i := range details {
		entry := &details[i]
		if entry.AzName == "" {
			entry.AzName = zones[aws.ToString(descriptions[i].SubnetId)]
		}
		if entry.AzName != "" && entry.InstanceType != "" {
			instanceTypes[entry.InstanceType] = struct{}{}
		}
	}
	if len(instanceTypes) == 0 {
		return subnetErr
	}
	prices, err := lookupSpotPrices(ctx, cfg, slices.Sorted(maps.Keys(instanceTypes)))
	if err != nil {
		return errors.Join(subnetErr, fmt.Errorf("look up Spot prices in %s: %w", cfg.Region, err))
	}
	for i := range details {
		entry := &details[i]
		if price := prices.InstanceTypes[entry.InstanceType]; price != nil {
			if zone := price.Regions[cfg.Region].Azs[entry.AzName]; zone != nil {
				entry.CurrentPrice = zone.CurPrice
			}
		}
	}
	return subnetErr
}
