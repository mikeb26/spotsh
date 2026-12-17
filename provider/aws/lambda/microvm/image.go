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
	maxBytes      uint64
	maxErr        error
	usedBytes     uint64
	usedErr       error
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

// ListImages returns the account's MicroVM images in the specified region.
func (*Provider) ListImages(ctx context.Context, region provider.RegionID) ([]spotsh.Image, error) {
	cfg, err := regionalConfig(ctx, region)
	if err != nil {
		return nil, err
	}
	images, err := listImages(ctx, cfg)
	if err != nil {
		return nil, err
	}
	var result []spotsh.Image
	for _, image := range images {
		image.loadCapacities(ctx)
		result = append(result, image)
	}
	return result, nil
}

// LookupImage returns an exact MicroVM image visible in the specified region.
func (*Provider) LookupImage(ctx context.Context, region provider.RegionID, id spotsh.ImageID) (spotsh.Image, error) {
	cfg, err := regionalConfig(ctx, region)
	if err != nil {
		return nil, err
	}
	image, err := lookupImage(ctx, cfg, id)
	if err != nil {
		return nil, err
	}
	image.loadCapacities(ctx)
	return image, nil
}

type imagePaginationTokens map[string]struct{}

func (tokens imagePaginationTokens) check(nextToken *string) error {
	next := aws.ToString(nextToken)
	if next == "" {
		return nil
	}
	if _, ok := tokens[next]; ok {
		return errRepeatedImageToken
	}
	tokens[next] = struct{}{}
	return nil
}

func listImages(ctx context.Context, cfg aws.Config) ([]*Image, error) {
	client := lambdamicrovms.NewFromConfig(cfg)
	pages := lambdamicrovms.NewListMicrovmImagesPaginator(client, &lambdamicrovms.ListMicrovmImagesInput{})
	tokens := make(imagePaginationTokens)
	var images []*Image
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("list MicroVM images in %s: %w", cfg.Region, err)
		}
		if err := tokens.check(page.NextToken); err != nil {
			return nil, fmt.Errorf("list MicroVM images in %s: %w", cfg.Region, err)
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

// checkLaunchImage checks availability using only image and version metadata.
func checkLaunchImage(ctx context.Context, client *lambdamicrovms.Client, region provider.RegionID, id spotsh.ImageID) (arn.ARN, error) {
	a, description, err := describeImage(ctx, client, region, id)
	if err != nil {
		return arn.ARN{}, err
	}
	if description.State != types.MicrovmImageStateCreated && description.State != types.MicrovmImageStateUpdated {
		return arn.ARN{}, fmt.Errorf("MicroVM image state %s: %w", description.State, errImageUnavailable)
	}
	version, err := getActiveImageVersion(ctx, client, id, aws.ToString(description.LatestActiveImageVersion))
	if err != nil {
		return arn.ARN{}, err
	}
	if version.State != types.MicrovmImageVersionStateSuccessful || version.Status != types.MicrovmImageVersionStatusActive {
		return arn.ARN{}, fmt.Errorf("MicroVM image version %q has state %q and status %q: %w",
			aws.ToString(version.ImageVersion), version.State, version.Status, errImageUnavailable)
	}
	return a, nil
}

func getActiveImageVersion(ctx context.Context, client *lambdamicrovms.Client, id spotsh.ImageID, activeVersion string) (*lambdamicrovms.GetMicrovmImageVersionOutput, error) {
	if activeVersion == "" {
		return nil, errNoActiveImageVersion
	}
	version, err := client.GetMicrovmImageVersion(ctx, &lambdamicrovms.GetMicrovmImageVersionInput{
		ImageIdentifier: aws.String(string(id)),
		ImageVersion:    aws.String(activeVersion),
	})
	if err != nil {
		return nil, fmt.Errorf("look up MicroVM image version %q: %w", activeVersion, err)
	}
	if aws.ToString(version.ImageArn) != string(id) || aws.ToString(version.ImageVersion) != activeVersion {
		return nil, errMismatchedImageVersion
	}
	return version, nil
}
