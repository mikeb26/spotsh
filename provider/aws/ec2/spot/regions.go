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
	"github.com/aws/aws-sdk-go-v2/config"

	"github.com/mikeb26/spotsh/provider"
	spotaws "github.com/mikeb26/spotsh/provider/aws"
)

func regionalConfig(ctx context.Context, region provider.RegionID) (aws.Config, error) {
	if err := ctx.Err(); err != nil {
		return aws.Config{}, err
	}
	if region == "all" {
		return aws.Config{}, errAllEC2Regions
	}
	if region == "" {
		return aws.Config{}, fmt.Errorf("expected a single EC2 region, got %q", region)
	}
	return config.LoadDefaultConfig(ctx, config.WithRegion(string(region)))
}

// SavedRegion returns the configured Spot region using only local settings.
func (p *Provider) SavedRegion() (provider.RegionID, error) {
	settings, err := p.loadSettings()
	return settings.DefaultRegion, err
}

// ResolveRegion selects an account-enabled EC2 region using the explicit
// request, the saved Spot default, or the AWS SDK default, in that order.
func (p *Provider) ResolveRegion(ctx context.Context, requested provider.RegionID) (provider.RegionID, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if requested == "" {
		var err error
		requested, err = p.SavedRegion()
		if err != nil {
			return "", err
		}
	}
	if requested == "all" {
		return "", fmt.Errorf("expected a single EC2 region, got %q", requested)
	}
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return "", err
	}
	region := cmp.Or(requested, provider.RegionID(cfg.Region))
	if err := validateRegions(ctx, cfg, region, ""); err != nil {
		return "", err
	}
	return region, nil
}

// ListRegions returns the default regions for aggregate Spot queries.
func (p *Provider) ListRegions(ctx context.Context) ([]provider.RegionID, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, err
	}
	if cfg.Region == "" {
		settings, err := p.loadSettings()
		if err != nil {
			return nil, err
		}
		cfg.Region = string(settings.DefaultRegion)
	}
	return spotaws.ListRegions(ctx, cfg)
}

// validateRegions uses one account listing for both the working region and a
// separately edited default. With no SDK region, the selection supplies the
// partition for discovery.
func validateRegions(ctx context.Context, cfg aws.Config, region, newDefault provider.RegionID) error {
	if region == "" {
		return errNoEC2Region
	}
	if region == "all" || newDefault == "all" {
		return errAllEC2Regions
	}
	cfg.Region = cmp.Or(cfg.Region, string(region))
	regions, err := spotaws.EnabledRegions(ctx, cfg)
	if err != nil {
		return err
	}
	for _, candidate := range []provider.RegionID{region, newDefault} {
		if candidate != "" && !slices.Contains(regions, candidate) {
			return fmt.Errorf("EC2 region %q is not enabled for this AWS account", candidate)
		}
	}
	return nil
}
