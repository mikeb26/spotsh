/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */

// Package aws provides regional discovery shared by spotsh's AWS providers.
package aws

import (
	"context"
	"fmt"
	"iter"
	"slices"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"

	"github.com/mikeb26/spotsh/provider"
)

// QueryRegionalConfigs resolves the region list once and runs query with a
// copy of cfg for each region. For "all" it uses the default AWS region list.
func QueryRegionalConfigs[T any](ctx context.Context, cfg aws.Config,
	query func(context.Context, aws.Config) (T, error)) (iter.Seq2[provider.RegionResult[T], error], error) {

	regions, err := regionalIDs(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return provider.QueryRegions(ctx, regions, func(work context.Context, region provider.RegionID) (T, error) {
		regional := cfg
		regional.Region = string(region)
		return query(work, regional)
	}), nil
}

func regionalIDs(ctx context.Context, cfg aws.Config) ([]provider.RegionID, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cfg.Region == "all" {
		return ListRegions(ctx, cfg)
	}
	return []provider.RegionID{provider.RegionID(cfg.Region)}, nil
}

// ListRegions returns the default regions for queries across an AWS account.
func ListRegions(ctx context.Context, cfg aws.Config) ([]provider.RegionID, error) {
	regions, err := EnabledRegions(ctx, cfg)
	if err != nil {
		return nil, err
	}
	// Temporarily skip Middle East (Bahrain) due to availability issues.
	return slices.DeleteFunc(regions, func(region provider.RegionID) bool {
		return region == "me-south-1"
	}), nil
}

// EnabledRegions lists all account-enabled regions in the partition selected
// by cfg. Use it to validate explicit regions or apply a service-specific
// availability check. For aggregate queries, use ListRegions.
func EnabledRegions(ctx context.Context, cfg aws.Config) ([]provider.RegionID, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cfg.Region == "" || cfg.Region == "all" {
		cfg.Region = "us-east-2"
	}
	response, err := ec2.NewFromConfig(cfg).DescribeRegions(ctx, &ec2.DescribeRegionsInput{
		AllRegions: aws.Bool(false),
	})
	if err != nil {
		return nil, fmt.Errorf("list enabled EC2 regions from %s: %w", cfg.Region, err)
	}
	regions := make([]provider.RegionID, 0, len(response.Regions))
	for _, entry := range response.Regions {
		if region := aws.ToString(entry.RegionName); region != "" && aws.ToString(entry.OptInStatus) != "not-opted-in" {
			regions = append(regions, provider.RegionID(region))
		}
	}
	slices.Sort(regions)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return regions, nil
}
