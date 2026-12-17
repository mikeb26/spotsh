/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/lambdamicrovms"
	"github.com/aws/aws-sdk-go-v2/service/lambdamicrovms/types"

	"github.com/mikeb26/spotsh/internal/config"
	"github.com/mikeb26/spotsh/provider"
)

// regionalDir returns the shared directory for image locks and instance records.
func regionalDir(region provider.RegionID) (string, error) {
	if err := validateRegion(region); err != nil {
		return "", err
	}
	root, err := config.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "microvms", string(region)), nil
}

// Serialize first use by local CLI processes. The service's unique image name
// and idempotency token also cover builders running on different machines.
func lockBuild(ctx context.Context, region provider.RegionID, imageARN string, progress io.Writer) (*os.File, error) {
	dir, err := regionalDir(region)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	scope := sha256.Sum256([]byte(imageARN))
	lock, err := os.OpenFile(filepath.Join(dir, fmt.Sprintf(".build-%x", scope[:16])), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	for first := true; ; first = false {
		if err = ctx.Err(); err != nil {
			lock.Close()
			return nil, err
		}
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return lock, nil
		}
		if errors.Is(err, syscall.EWOULDBLOCK) {
			if first {
				fmt.Fprintln(progress, "Waiting for another spotsh launch to finish setting up the MicroVM image...")
			}
			err = waitInterval(ctx, 100*time.Millisecond)
			if err == nil {
				continue
			}
		}
		lock.Close()
		return nil, err
	}
}

func (r imageRecipe) ensureImage(ctx context.Context, cfg aws.Config, svc *lambdamicrovms.Client, location buildLocation, choices buildResources, progress io.Writer) (string, error) {
	id := location.imageARN(r.name)
	get := &lambdamicrovms.GetMicrovmImageInput{ImageIdentifier: &id}
	image, err := svc.GetMicrovmImage(ctx, get)
	if apiErrorIs(err, "ResourceNotFoundException") {
		lock, lockErr := lockBuild(ctx, location.region, id, progress)
		if lockErr != nil {
			return "", lockErr
		}
		defer lock.Close()
		// Another launch may have completed the build while we waited.
		image, err = svc.GetMicrovmImage(ctx, get)
	}

	const waitMessage = "Waiting for Lambda to finish building the MicroVM image. This can take several minutes."
	waiting := false
	if apiErrorIs(err, "ResourceNotFoundException") {
		resources, settingsErr := location.resources(choices)
		if settingsErr != nil {
			return "", settingsErr
		}
		fmt.Fprintf(progress, "Performing one-time setup for this MicroVM image in %s. Later launches will reuse it.\n", location.region)
		if err := location.provision(ctx, cfg, resources, progress); err != nil {
			return "", err
		}
		if err := r.create(ctx, cfg, svc, location, resources, progress); err != nil {
			return "", err
		}
		fmt.Fprintln(progress, waitMessage)
		waiting = true
		image, err = visibleImage(ctx, svc, get)
	}
	if err != nil {
		return "", err
	}

	for {
		if aws.ToString(image.Name) != r.name || aws.ToString(image.ImageArn) != id ||
			image.Tags[ownerTag] != "spotsh" || image.Tags[recipeTag] != r.version {
			return "", fmt.Errorf("MicroVM image %s: %w", r.name, errImageRecipeCollision)
		}
		switch image.State {
		case types.MicrovmImageStateCreated, types.MicrovmImageStateUpdated:
			if waiting {
				fmt.Fprintln(progress, "MicroVM image is ready.")
			}
			return id, nil
		case types.MicrovmImageStateCreating, types.MicrovmImageStateUpdating:
			if !waiting {
				fmt.Fprintln(progress, waitMessage)
				waiting = true
			}
			if err := waitInterval(ctx, 2*time.Second); err != nil {
				return "", fmt.Errorf("waiting for image %s: %w", r.name, err)
			}
			image, err = svc.GetMicrovmImage(ctx, get)
			if err != nil {
				return "", err
			}
		case types.MicrovmImageStateCreateFailed, "CREATION_FAILED", types.MicrovmImageStateUpdateFailed:
			return "", imageFailure(ctx, svc, image)
		default:
			return "", fmt.Errorf("MicroVM image %s is %s: %w", r.name, image.State, errImageUnavailable)
		}
	}
}

func visibleImage(ctx context.Context, svc *lambdamicrovms.Client, get *lambdamicrovms.GetMicrovmImageInput) (*lambdamicrovms.GetMicrovmImageOutput, error) {
	visibility, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	for {
		image, err := svc.GetMicrovmImage(visibility, get)
		if !apiErrorIs(err, "ResourceNotFoundException") {
			return image, err
		}
		if err := waitInterval(visibility, time.Second); err != nil {
			return nil, fmt.Errorf("waiting for the newly created MicroVM image to become visible: %w", err)
		}
	}
}

func imageFailure(ctx context.Context, svc *lambdamicrovms.Client, image *lambdamicrovms.GetMicrovmImageOutput) error {
	failure := fmt.Sprintf("MicroVM image %s is %s", aws.ToString(image.Name), image.State)
	reason, err := failedBuildReason(ctx, svc, image)
	if err != nil {
		return fmt.Errorf("%s. Retrieving the build failure reason: %w", failure, err)
	}
	if reason != "" {
		return fmt.Errorf("%s: %s", failure, reason)
	}
	return fmt.Errorf("%s. See CloudWatch log group /aws/lambda-microvms/%s", failure, aws.ToString(image.Name))
}

func failedBuildReason(ctx context.Context, svc *lambdamicrovms.Client, image *lambdamicrovms.GetMicrovmImageOutput) (string, error) {
	version := image.LatestFailedImageVersion
	if aws.ToString(version) != "" {
		v, err := svc.GetMicrovmImageVersion(ctx, &lambdamicrovms.GetMicrovmImageVersionInput{ImageIdentifier: image.ImageArn, ImageVersion: version})
		if err != nil {
			return "", err
		}
		if reason := aws.ToString(v.StateReason); reason != "" {
			return reason, nil
		}
	} else {
		versions := lambdamicrovms.NewListMicrovmImageVersionsPaginator(svc, &lambdamicrovms.ListMicrovmImageVersionsInput{ImageIdentifier: image.ImageArn})
		version = nil
		tokens := make(imagePaginationTokens)
		for version == nil && versions.HasMorePages() {
			page, err := versions.NextPage(ctx)
			if err != nil {
				return "", err
			}
			if err := tokens.check(page.NextToken); err != nil {
				return "", err
			}
			for _, v := range page.Items {
				if v.State == types.MicrovmImageVersionStateFailed {
					if reason := aws.ToString(v.StateReason); reason != "" {
						return reason, nil
					}
					version = v.ImageVersion
					break
				}
			}
		}
	}
	if aws.ToString(version) == "" {
		return "", nil
	}
	builds := lambdamicrovms.NewListMicrovmImageBuildsPaginator(svc, &lambdamicrovms.ListMicrovmImageBuildsInput{ImageIdentifier: image.ImageArn, ImageVersion: version})
	tokens := make(imagePaginationTokens)
	for builds.HasMorePages() {
		page, err := builds.NextPage(ctx)
		if err != nil {
			return "", err
		}
		if err := tokens.check(page.NextToken); err != nil {
			return "", err
		}
		for _, build := range page.Items {
			if build.BuildState == types.BuildStateFailed && aws.ToString(build.StateReason) != "" {
				return *build.StateReason, nil
			}
		}
	}
	return "", nil
}
