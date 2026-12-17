/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"context"
	"fmt"
	"math"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/lambdamicrovms"
	"github.com/aws/aws-sdk-go-v2/service/lambdamicrovms/types"

	"github.com/mikeb26/spotsh"
)

// MaxCapacity returns the launch version's logical disk capacity in bytes.
func (image *Image) MaxCapacity() (uint64, error) {
	return image.maxBytes, image.maxErr
}

// UsedCapacity returns the estimated storage for the account's retained builds.
func (image *Image) UsedCapacity() (uint64, error) {
	return image.usedBytes, image.usedErr
}

func (image *Image) loadCapacities(ctx context.Context) {
	image.maxBytes, image.maxErr = image.readDiskCapacity(ctx)
	if image.owner == spotsh.ImageOwnerSelf {
		image.usedBytes, image.usedErr = image.readUsedCapacity(ctx)
	}
}

func (image *Image) readDiskCapacity(ctx context.Context) (uint64, error) {
	if image.activeVersion == "" {
		return 0, nil
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	version, err := getActiveImageVersion(ctx, image.client, image.id, image.activeVersion)
	if err != nil {
		return 0, err
	}
	var baseline int32
	for _, resources := range version.Resources {
		memory := aws.ToInt32(resources.MinimumMemoryInMiB)
		if memory == 0 {
			continue
		}
		if baseline != 0 && memory != baseline {
			return 0, nil
		}
		baseline = memory
	}
	return diskCapacityForBaseline(baseline), nil
}

func diskCapacityForBaseline(memoryMiB int32) uint64 {
	// Interpret the documented AWS disk sizing tiers in binary units.
	// https://docs.aws.amazon.com/lambda/latest/dg/microvms-images.html
	const gib = 1 << 30
	switch memoryMiB {
	case 512:
		return 10 * gib
	case 1024:
		return 16 * gib
	case 2048:
		return 32 * gib
	case 4096:
		return 64 * gib
	case 8192:
		return 128 * gib
	default:
		return 0
	}
}

func (image *Image) readUsedCapacity(ctx context.Context) (uint64, error) {
	pages := lambdamicrovms.NewListMicrovmImageVersionsPaginator(image.client, &lambdamicrovms.ListMicrovmImageVersionsInput{
		ImageIdentifier: aws.String(string(image.id)),
	})
	tokens := make(imagePaginationTokens)
	seen := make(map[string]struct{})
	var total uint64
	complete := true
	for pages.HasMorePages() {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		page, err := pages.NextPage(ctx)
		if err != nil {
			return 0, fmt.Errorf("list MicroVM image versions: %w", err)
		}
		if err := tokens.check(page.NextToken); err != nil {
			return 0, fmt.Errorf("list MicroVM image versions: %w", err)
		}
		for _, entry := range page.Items {
			if entry.State == types.MicrovmImageVersionStateDeleted {
				continue
			}
			if arn := aws.ToString(entry.ImageArn); arn != "" && arn != string(image.id) {
				return 0, errMismatchedImageVersion
			}
			version := aws.ToString(entry.ImageVersion)
			if version == "" {
				complete = false
				continue
			}
			if _, ok := seen[version]; ok {
				continue
			}
			seen[version] = struct{}{}
			bytes, known, err := image.readVersionStorage(ctx, version)
			if err != nil {
				return 0, fmt.Errorf("read MicroVM image version %q storage: %w", version, err)
			}
			if bytes > math.MaxUint64-total {
				return 0, errSnapshotSizeOverflow
			}
			total += bytes
			complete = complete && known
		}
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if !complete {
		return 0, nil
	}
	return total, nil
}

func (image *Image) readVersionStorage(ctx context.Context, version string) (uint64, bool, error) {
	pages := lambdamicrovms.NewListMicrovmImageBuildsPaginator(image.client, &lambdamicrovms.ListMicrovmImageBuildsInput{
		ImageIdentifier: aws.String(string(image.id)),
		ImageVersion:    aws.String(version),
	})
	tokens := make(imagePaginationTokens)
	seen := make(map[string]struct{})
	var total uint64
	complete := true
	for pages.HasMorePages() {
		if err := ctx.Err(); err != nil {
			return 0, false, err
		}
		page, err := pages.NextPage(ctx)
		if err != nil {
			return 0, false, fmt.Errorf("list MicroVM image builds: %w", err)
		}
		if err := tokens.check(page.NextToken); err != nil {
			return 0, false, fmt.Errorf("list MicroVM image builds: %w", err)
		}
		for _, entry := range page.Items {
			if !mayRetainSnapshot(entry.BuildState) {
				continue
			}
			if arn := aws.ToString(entry.ImageArn); arn != "" && arn != string(image.id) {
				return 0, false, errMismatchedImageBuild
			}
			if listedVersion := aws.ToString(entry.ImageVersion); listedVersion != "" && listedVersion != version {
				return 0, false, errMismatchedImageBuild
			}
			id := aws.ToString(entry.BuildId)
			if id == "" {
				complete = false
				continue
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			bytes, known, err := image.readBuildStorage(ctx, version, id)
			if err != nil {
				return 0, false, fmt.Errorf("read MicroVM image build %q: %w", id, err)
			}
			if bytes > math.MaxUint64-total {
				return 0, false, errSnapshotSizeOverflow
			}
			total += bytes
			complete = complete && known
		}
	}
	return total, complete, nil
}

func mayRetainSnapshot(state types.BuildState) bool {
	switch state {
	case types.BuildStateFailed, types.BuildStatePending, types.BuildStateInProgress:
		return false
	default:
		return true
	}
}

func (image *Image) readBuildStorage(ctx context.Context, version, id string) (uint64, bool, error) {
	if err := ctx.Err(); err != nil {
		return 0, false, err
	}
	build, err := image.client.GetMicrovmImageBuild(ctx, &lambdamicrovms.GetMicrovmImageBuildInput{
		ImageIdentifier: aws.String(string(image.id)),
		ImageVersion:    aws.String(version),
		BuildId:         aws.String(id),
	})
	if err != nil {
		return 0, false, err
	}
	if (build.ImageArn != nil && *build.ImageArn != string(image.id)) ||
		(build.ImageVersion != nil && *build.ImageVersion != version) ||
		(build.BuildId != nil && *build.BuildId != id) {
		return 0, false, errMismatchedImageBuild
	}
	if !mayRetainSnapshot(build.BuildState) {
		return 0, true, nil
	}
	snapshot := build.SnapshotBuild
	if snapshot == nil {
		return 0, false, nil
	}
	disk := aws.ToInt64(snapshot.DiskSnapshotSizeInBytes)
	memory := aws.ToInt64(snapshot.MemorySnapshotSizeInBytes)
	if disk < 0 || memory < 0 {
		return 0, false, errNegativeSnapshotSize
	}
	if snapshot.DiskSnapshotSizeInBytes == nil || snapshot.MemorySnapshotSizeInBytes == nil {
		return 0, false, nil
	}
	return uint64(disk) + uint64(memory), true, nil
}
