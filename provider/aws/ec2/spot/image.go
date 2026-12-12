/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import (
	"context"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider"
	"github.com/mikeb26/spotsh/provider/aws/ec2"
)

// ListImages returns the account's AMIs in the specified region.
func (*Provider) ListImages(ctx context.Context, region provider.RegionID) ([]spotsh.Image, error) {
	cfg, err := regionalConfig(ctx, region)
	if err != nil {
		return nil, err
	}
	images, err := ec2.ListImages(ctx, cfg)
	if err != nil {
		return nil, err
	}
	var result []spotsh.Image
	if len(images) != 0 {
		result = make([]spotsh.Image, len(images))
		for i, image := range images {
			result[i] = image
		}
	}
	return result, nil
}

// LookupImage returns an exact AMI visible to the account in the specified region.
func (*Provider) LookupImage(ctx context.Context, region provider.RegionID, id spotsh.ImageID) (spotsh.Image, error) {
	cfg, err := regionalConfig(ctx, region)
	if err != nil {
		return nil, err
	}
	image, err := ec2.LookupImage(ctx, cfg, id)
	if err != nil {
		return nil, err
	}
	return image, nil
}
