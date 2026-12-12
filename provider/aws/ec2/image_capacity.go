/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package ec2

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
)

// MaxCapacity returns the logical EBS volume capacity specified by the AMI.
func (image *Image) MaxCapacity() (uint64, error) {
	var total uint64
	for _, mapping := range image.description.BlockDeviceMappings {
		if mapping.Ebs == nil || mapping.Ebs.VolumeSize == nil {
			continue
		}
		gib := *mapping.Ebs.VolumeSize
		if gib < 0 || uint64(gib)<<30 > math.MaxUint64-total {
			return 0, fmt.Errorf("read disk capacity for AMI %q: invalid total EBS volume size", image.ID())
		}
		total += uint64(gib) << 30
	}
	return total, nil
}

// UsedCapacity returns the observed storage estimate for the AMI's
// account-owned EBS snapshots.
func (image *Image) UsedCapacity() (uint64, error) {
	return image.usedBytes, image.usedErr
}

type snapshotCapacity struct {
	bytes uint64
	err   error
}

func loadImageUsedCapacities(ctx context.Context, client *ec2.Client, images []*Image) {
	byImage := make([]map[string]struct{}, len(images))
	capacities := make(map[string]snapshotCapacity)
	for i, image := range images {
		ids := make(map[string]struct{})
		for _, mapping := range image.description.BlockDeviceMappings {
			if mapping.Ebs == nil {
				continue
			}
			if id := aws.ToString(mapping.Ebs.SnapshotId); id != "" {
				ids[id] = struct{}{}
				capacities[id] = snapshotCapacity{}
			}
		}
		byImage[i] = ids
	}

	// Batch across the inventory so a snapshot shared by multiple AMIs is
	// described once. The filter keeps foreign and unavailable IDs out.
	const batchSize = 100
	for batch := range slices.Chunk(slices.Sorted(maps.Keys(capacities)), batchSize) {
		readSnapshotCapacities(ctx, client, batch, capacities)
	}
	for i, image := range images {
		var total uint64
		for _, id := range slices.Sorted(maps.Keys(byImage[i])) {
			capacity := capacities[id]
			if capacity.err != nil {
				image.usedErr = fmt.Errorf("read snapshot %q for AMI %q: %w", id, image.ID(), capacity.err)
				break
			}
			if capacity.bytes > math.MaxUint64-total {
				image.usedErr = fmt.Errorf("read estimated storage for AMI %q: invalid total EBS snapshot size", image.ID())
				break
			}
			total += capacity.bytes
		}
		if image.usedErr == nil {
			image.usedBytes = total
		}
	}
}

func readSnapshotCapacities(ctx context.Context, client *ec2.Client, ids []string, capacities map[string]snapshotCapacity) {
	paginator := ec2.NewDescribeSnapshotsPaginator(client, &ec2.DescribeSnapshotsInput{
		OwnerIds:   []string{"self"},
		MaxResults: aws.Int32(100),
		Filters: []types.Filter{{
			Name:   aws.String("snapshot-id"),
			Values: ids,
		}},
	})
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			for _, id := range ids {
				capacities[id] = snapshotCapacity{err: err}
			}
			return
		}
		for _, snapshot := range page.Snapshots {
			id := aws.ToString(snapshot.SnapshotId)
			if _, requested := slices.BinarySearch(ids, id); !requested {
				continue
			}
			bytes := aws.ToInt64(snapshot.FullSnapshotSizeInBytes)
			if bytes < 0 {
				capacities[id] = snapshotCapacity{err: fmt.Errorf("EC2 returned a negative snapshot size")}
				continue
			}
			capacities[id] = snapshotCapacity{bytes: uint64(bytes)}
		}
	}
}
