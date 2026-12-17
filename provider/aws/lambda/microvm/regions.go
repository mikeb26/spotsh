/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"context"
	"fmt"
	"regexp"
	"slices"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/lambdamicrovms"

	"github.com/mikeb26/spotsh/provider"
	spotaws "github.com/mikeb26/spotsh/provider/aws"
)

var regionName = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)+-[0-9]+$`)

func validateRegion(region provider.RegionID) error {
	switch {
	case region == "":
		return errNoRegion
	case region == "all":
		return errAllRegions
	case !regionName.MatchString(string(region)):
		return fmt.Errorf("invalid MicroVM region %q", region)
	default:
		return nil
	}
}

func regionalConfig(ctx context.Context, region provider.RegionID) (aws.Config, error) {
	if err := ctx.Err(); err != nil {
		return aws.Config{}, err
	}
	if err := validateRegion(region); err != nil {
		return aws.Config{}, err
	}
	return config.LoadDefaultConfig(ctx, config.WithRegion(string(region)))
}

// ResolveRegion selects and probes the explicit region, saved MicroVM default,
// or AWS SDK default, in that order.
func (p *Provider) ResolveRegion(ctx context.Context, requested provider.RegionID) (provider.RegionID, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if requested == "" {
		var err error
		requested, err = p.savedRegion()
		if err != nil {
			return "", err
		}
	}
	var cfg aws.Config
	var err error
	if requested == "" {
		cfg, err = config.LoadDefaultConfig(ctx)
	} else {
		cfg, err = regionalConfig(ctx, requested)
	}
	if err != nil {
		return "", err
	}
	if err := requireRegion(ctx, cfg); err != nil {
		return "", err
	}
	return provider.RegionID(cfg.Region), nil
}

func requireRegion(ctx context.Context, cfg aws.Config) error {
	available, err := probeRegion(ctx, cfg)
	if err != nil {
		return err
	}
	if !available {
		return fmt.Errorf("Lambda MicroVMs are unavailable in %s", cfg.Region)
	}
	return nil
}

// ListRegions lists the account-enabled regions with managed MicroVM images.
func (p *Provider) ListRegions(ctx context.Context) ([]provider.RegionID, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, err
	}
	if cfg.Region == "" {
		region, err := p.savedRegion()
		if err != nil {
			return nil, err
		}
		if region != "" {
			if err := validateRegion(region); err != nil {
				return nil, err
			}
		}
		cfg.Region = string(region)
	}
	enabled, err := spotaws.EnabledRegions(ctx, cfg)
	if err != nil {
		return nil, err
	}
	supported := make([]provider.RegionID, 0, len(enabled))
	query := func(ctx context.Context, region provider.RegionID) (bool, error) {
		regional := cfg
		regional.Region = string(region)
		return probeRegion(ctx, regional)
	}
	for result, err := range provider.QueryRegions(ctx, enabled, query) {
		if err != nil {
			return nil, err
		}
		if result.Value {
			supported = append(supported, result.Region)
		}
	}
	slices.Sort(supported)
	return supported, nil
}

func probeRegion(ctx context.Context, cfg aws.Config) (bool, error) {
	if err := validateRegion(provider.RegionID(cfg.Region)); err != nil {
		return false, err
	}
	images, err := lambdamicrovms.NewFromConfig(cfg).ListManagedMicrovmImages(ctx, &lambdamicrovms.ListManagedMicrovmImagesInput{
		MaxResults: aws.Int32(1),
	})
	if err != nil {
		return false, fmt.Errorf("probe managed MicroVM images in %s: %w", cfg.Region, err)
	}
	return len(images.Items) != 0, ctx.Err()
}
