/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"context"
	"fmt"
	"os"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/service/lambdamicrovms"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider"
)

func (p *Provider) selectImage(ctx context.Context, cfg aws.Config, svc *lambdamicrovms.Client, imageID spotsh.ImageID, archivePath string) (arn.ARN, error) {
	if imageID != "" && archivePath != "" {
		return arn.ARN{}, errConflictingLaunchImage
	}
	if err := ctx.Err(); err != nil {
		return arn.ARN{}, err
	}
	region := provider.RegionID(cfg.Region)
	if err := validateRegion(region); err != nil {
		return arn.ARN{}, err
	}
	if imageID != "" {
		return checkLaunchImage(ctx, svc, region, imageID)
	}

	settingsFile, err := p.settingsFile()
	if err != nil {
		return arn.ARN{}, err
	}
	saved, err := settingsFile.Load()
	if err != nil {
		return arn.ARN{}, err
	}
	var recipe imageRecipe
	if archivePath == "" {
		if image := saved.Images[region]; image != "" {
			return checkLaunchImage(ctx, svc, region, spotsh.ImageID(image))
		}
		recipe, err = defaultRecipe()
	} else {
		file, openErr := os.Open(archivePath)
		if openErr != nil {
			return arn.ARN{}, openErr
		}
		defer file.Close()
		info, statErr := file.Stat()
		if statErr != nil {
			return arn.ARN{}, statErr
		}
		recipe, err = readRecipe("spotsh-custom", file, info.Size())
	}
	if err != nil {
		return arn.ARN{}, err
	}

	location, err := callerLocation(ctx, cfg)
	if err != nil {
		return arn.ARN{}, err
	}
	id, err := recipe.ensureImage(ctx, cfg, svc, location, saved.Builds[location.accountKey()][region], p.progress)
	if err != nil {
		return arn.ARN{}, fmt.Errorf("prepare MicroVM image %s in %s: %w", recipe.name, region, err)
	}
	return imageARN(id, region)
}
