/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/service/lambdamicrovms"
	"github.com/aws/aws-sdk-go-v2/service/lambdamicrovms/types"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider"
)

const managedImageAccount = "aws"

func imageARN(image string, region provider.RegionID) (arn.ARN, error) {
	a, err := arn.Parse(image)
	if err != nil || a.Partition == "" || a.Service != "lambda" || a.Region != string(region) ||
		(a.AccountID != managedImageAccount && !accountID.MatchString(a.AccountID)) ||
		!strings.HasPrefix(a.Resource, "microvm-image:") || a.Resource == "microvm-image:" {
		return arn.ARN{}, fmt.Errorf("%w in %s with launch --image or save one for %s with spotsh config", errInvalidImageARN, region, ID)
	}
	return a, nil
}

// Image holds a MicroVM image and its last observed metadata.
type Image struct {
	client        *lambdamicrovms.Client
	id            spotsh.ImageID
	owner         spotsh.ImageOwner
	name          string
	state         types.MicrovmImageState
	activeVersion string
}

func newImage(client *lambdamicrovms.Client, id spotsh.ImageID, owner spotsh.ImageOwner, name *string, state types.MicrovmImageState, activeVersion *string) *Image {
	return &Image{
		client:        client,
		id:            id,
		owner:         owner,
		name:          aws.ToString(name),
		state:         state,
		activeVersion: aws.ToString(activeVersion),
	}
}

func (image *Image) ID() spotsh.ImageID       { return image.id }
func (image *Image) Owner() spotsh.ImageOwner { return image.owner }
func (image *Image) Name() (string, error)    { return image.name, nil }

func (image *Image) State() (spotsh.ImageState, error) {
	switch image.state {
	case types.MicrovmImageStateCreating, types.MicrovmImageStateUpdating:
		return spotsh.ImageStateCreating, nil
	case types.MicrovmImageStateCreated, types.MicrovmImageStateUpdated:
		return spotsh.ImageStateReady, nil
	case types.MicrovmImageStateCreateFailed, "CREATION_FAILED", types.MicrovmImageStateUpdateFailed, types.MicrovmImageStateDeleteFailed, "DELETION_FAILED":
		return spotsh.ImageStateFailed, nil
	case types.MicrovmImageStateDeleting:
		return spotsh.ImageStateDeleting, nil
	case types.MicrovmImageStateDeleted:
		return spotsh.ImageStateDeleted, nil
	default:
		return spotsh.ImageStateUnknown, nil
	}
}

// Destroy requests deletion of an image owned by the current account.
func (image *Image) Destroy(ctx context.Context) error {
	if image.owner != spotsh.ImageOwnerSelf {
		return fmt.Errorf("delete MicroVM image: ownership by this account is required: %w", errors.ErrUnsupported)
	}
	_, err := image.client.DeleteMicrovmImage(ctx, &lambdamicrovms.DeleteMicrovmImageInput{
		ImageIdentifier: aws.String(string(image.id)),
	})
	if err != nil {
		return fmt.Errorf("delete MicroVM image: %w", err)
	}
	return nil
}

func listImages(ctx context.Context, cfg aws.Config) ([]*Image, error) {
	client := lambdamicrovms.NewFromConfig(cfg)
	pages := lambdamicrovms.NewListMicrovmImagesPaginator(client, &lambdamicrovms.ListMicrovmImagesInput{})
	seen := make(map[string]struct{})
	var images []*Image
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("list MicroVM images in %s: %w", cfg.Region, err)
		}
		if next := aws.ToString(page.NextToken); next != "" {
			if _, ok := seen[next]; ok {
				return nil, fmt.Errorf("list MicroVM images in %s: %w", cfg.Region, errRepeatedImageToken)
			}
			seen[next] = struct{}{}
		}
		for _, entry := range page.Items {
			id := aws.ToString(entry.ImageArn)
			a, err := imageARN(id, provider.RegionID(cfg.Region))
			if err != nil || a.AccountID == managedImageAccount {
				return nil, fmt.Errorf("list MicroVM images in %s: %w", cfg.Region, errInvalidListedImage)
			}
			images = append(images, newImage(client, spotsh.ImageID(id), spotsh.ImageOwnerSelf,
				entry.Name, entry.State, entry.LatestActiveImageVersion))
		}
	}
	return images, nil
}

func lookupImage(ctx context.Context, cfg aws.Config, id spotsh.ImageID) (*Image, error) {
	client := lambdamicrovms.NewFromConfig(cfg)
	a, description, err := describeImage(ctx, client, provider.RegionID(cfg.Region), id)
	if err != nil {
		return nil, err
	}
	owner := spotsh.ImageOwnerProvider
	if a.AccountID != managedImageAccount {
		location, err := callerLocation(ctx, cfg)
		if err != nil {
			return nil, err
		}
		owner = spotsh.ImageOwnerThirdParty
		if a.Partition == location.partition && a.AccountID == location.account {
			owner = spotsh.ImageOwnerSelf
		}
	}
	return newImage(client, id, owner, description.Name, description.State, description.LatestActiveImageVersion), nil
}

func describeImage(ctx context.Context, client *lambdamicrovms.Client, region provider.RegionID, id spotsh.ImageID) (arn.ARN, *lambdamicrovms.GetMicrovmImageOutput, error) {
	a, err := imageARN(string(id), region)
	if err != nil {
		return arn.ARN{}, nil, err
	}
	description, err := client.GetMicrovmImage(ctx, &lambdamicrovms.GetMicrovmImageInput{
		ImageIdentifier: aws.String(string(id)),
	})
	if err != nil {
		return arn.ARN{}, nil, fmt.Errorf("look up MicroVM image in %s: %w", region, err)
	}
	if aws.ToString(description.ImageArn) != string(id) {
		return arn.ARN{}, nil, errMismatchedImageARN
	}
	return a, description, nil
}
