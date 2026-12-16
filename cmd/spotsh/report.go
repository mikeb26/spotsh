/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"fmt"

	"github.com/mikeb26/spotsh/provider"
)

func (c *cli) reportRegions() ([]provider.RegionID, error) {
	if err := c.ctx.Err(); err != nil {
		return nil, err
	}
	p := c.backend.Provider
	if c.region == "all" {
		regions, err := p.ListRegions(c.ctx)
		if err != nil {
			return nil, fmt.Errorf("list regions: %w", err)
		}
		return regions, nil
	}
	region, err := p.ResolveRegion(c.ctx, c.region)
	if err != nil {
		return nil, err
	}
	return []provider.RegionID{region}, nil
}
