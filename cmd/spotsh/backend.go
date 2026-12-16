/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"flag"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"

	"github.com/mikeb26/spotsh/internal/config"
	"github.com/mikeb26/spotsh/provider"
	"github.com/mikeb26/spotsh/provider/aws/ec2/spot"
)

type backend struct {
	provider        provider.Provider
	bindLaunchFlags func(*flag.FlagSet, *launchFlags)
}

func registeredBackends() []backend {
	return []backend{{provider: spot.New(), bindLaunchFlags: bindSpotLaunchFlags}}
}

func (c *cli) selectBackend(explicit *string) error {
	id := spot.ID
	if explicit != nil {
		id = provider.ProviderID(*explicit)
	} else {
		file, err := config.GlobalFile()
		if err != nil {
			return err
		}
		settings, err := file.Load()
		if err != nil {
			return err
		}
		if settings.DefaultProvider != "" {
			id = settings.DefaultProvider
		}
	}

	selected, err := c.findBackend(id)
	if err != nil {
		return err
	}
	c.backend = selected
	return nil
}

func (c *cli) findBackend(id provider.ProviderID) (backend, error) {
	choices := make([]string, 0, len(c.backends))
	for _, b := range c.backends {
		if b.provider.ID() == id {
			return b, nil
		}
		choices = append(choices, string(b.provider.ID()))
	}
	return backend{}, fmt.Errorf("unknown backend %q (available: %s)", id, strings.Join(choices, ", "))
}

func (c *cli) loadAWSConfig(region provider.RegionID) (aws.Config, error) {
	if region == "" {
		return awsconfig.LoadDefaultConfig(c.ctx)
	}
	return awsconfig.LoadDefaultConfig(c.ctx, awsconfig.WithRegion(string(region)))
}

// legacyAWSConfig prepares the EC2 handlers that still use the AWS SDK config.
func (c *cli) legacyAWSConfig(allowAll, checkUpgrade bool) (aws.Config, error) {
	region := c.region
	if region == "all" {
		if !allowAll {
			return aws.Config{}, errAggregateRegion
		}
	} else {
		var err error
		region, err = c.backend.provider.ResolveRegion(c.ctx, region)
		if err != nil {
			return aws.Config{}, err
		}
	}
	cfg, err := c.loadAWSConfig(region)
	if err != nil {
		return aws.Config{}, err
	}
	if checkUpgrade && c.checkUpgrade != nil {
		c.checkUpgrade()
	}
	return cfg, nil
}
