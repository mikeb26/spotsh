/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider"
)

func (c *cli) selectInstance(id spotsh.InstanceID, autoLaunch bool) (spotsh.Instance, provider.RegionID, error) {
	if err := c.ctx.Err(); err != nil {
		return nil, "", err
	}
	if c.region == "all" {
		return nil, "", errAggregateRegion
	}
	p := c.backend.Provider
	region, err := p.ResolveRegion(c.ctx, c.region)
	if err != nil {
		return nil, "", err
	}
	if c.checkUpgrade != nil {
		c.checkUpgrade()
	}
	if err := c.ctx.Err(); err != nil {
		return nil, "", err
	}
	if id != "" {
		instance, err := p.LookupInstance(c.ctx, region, id)
		return instance, region, err
	}

	instances, err := p.ListInstances(c.ctx, region)
	if err != nil {
		return nil, "", fmt.Errorf("look up shells in %s: %w", region, err)
	}
	if autoLaunch {
		var eligible []spotsh.Instance
		for _, instance := range instances {
			state, err := instance.State()
			if err != nil {
				return nil, "", fmt.Errorf("read state of instance %s: %w", instance.ID(), err)
			}
			switch state {
			case spotsh.InstanceStatePending, spotsh.InstanceStateRunning,
				spotsh.InstanceStateSuspending, spotsh.InstanceStateSuspended:
				eligible = append(eligible, instance)
			}
		}
		instances = eligible
	}
	if err := c.ctx.Err(); err != nil {
		return nil, "", err
	}

	switch len(instances) {
	case 0:
		if !autoLaunch {
			return nil, "", fmt.Errorf("%w in %s", errNoInstances, region)
		}
		global, err := loadLaunchSettings()
		if err != nil {
			return nil, "", err
		}
		if err := c.ctx.Err(); err != nil {
			return nil, "", err
		}
		fmt.Fprintf(c.errOut, "Launching new shell in %s...\n", region)
		instance, err := p.Launch(c.ctx, region, spotsh.InstanceLaunchOptions{OS: global.OperatingSystem()}, nil)
		return instance, region, err
	case 1:
		return instances[0], region, nil
	default:
		ids := make([]string, 0, len(instances))
		for _, instance := range instances {
			ids = append(ids, string(instance.ID()))
		}
		slices.Sort(ids)
		return nil, "", fmt.Errorf("%w:\n\t%s", errAmbiguousInstances, strings.Join(ids, "\n\t"))
	}
}
