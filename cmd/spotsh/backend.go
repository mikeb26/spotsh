/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"

	"github.com/mikeb26/spotsh/cmd/spotsh/backend"
	"github.com/mikeb26/spotsh/cmd/spotsh/backend/aws/ec2/spot"
	"github.com/mikeb26/spotsh/internal/config"
	"github.com/mikeb26/spotsh/provider"
)

func registeredBackends() []backend.Backend {
	return []backend.Backend{spot.New()}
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

func (c *cli) findBackend(id provider.ProviderID) (backend.Backend, error) {
	choices := make([]string, 0, len(c.backends))
	for _, b := range c.backends {
		if b.Provider.ID() == id {
			return b, nil
		}
		choices = append(choices, string(b.Provider.ID()))
	}
	return backend.Backend{}, fmt.Errorf("unknown backend %q (available: %s)", id, strings.Join(choices, ", "))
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
		region, err = c.backend.Provider.ResolveRegion(c.ctx, region)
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
