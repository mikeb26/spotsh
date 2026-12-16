/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"slices"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider"
	providerec2 "github.com/mikeb26/spotsh/provider/aws/ec2"
)

const managedInstanceTag = providerec2.DefaultTagPrefix + "." + providerec2.UserTagSuffix

var _ spotsh.Instance = (*instance)(nil)

// instance retains the observed EC2 description and its regional configuration.
type instance struct {
	cfg         aws.Config
	description types.Instance
	detailBatch *instanceDetailBatch
	detailIndex int
}

func (inst *instance) ID() spotsh.InstanceID {
	return spotsh.InstanceID(aws.ToString(inst.description.InstanceId))
}

func (inst *instance) SourceImageID() spotsh.ImageID {
	return spotsh.ImageID(aws.ToString(inst.description.ImageId))
}

func (inst *instance) Name() (string, error) {
	for _, tag := range inst.description.Tags {
		if aws.ToString(tag.Key) == "Name" {
			return aws.ToString(tag.Value), nil
		}
	}
	return "", nil
}

func (inst *instance) State() (spotsh.InstanceState, error) {
	if inst.description.State != nil {
		switch inst.description.State.Name {
		case types.InstanceStateNamePending:
			return spotsh.InstanceStatePending, nil
		case types.InstanceStateNameRunning:
			return spotsh.InstanceStateRunning, nil
		case types.InstanceStateNameStopping:
			return spotsh.InstanceStateStopping, nil
		case types.InstanceStateNameStopped:
			return spotsh.InstanceStateStopped, nil
		case types.InstanceStateNameShuttingDown:
			return spotsh.InstanceStateTerminating, nil
		case types.InstanceStateNameTerminated:
			return spotsh.InstanceStateTerminated, nil
		}
	}
	return spotsh.InstanceStateUnknown, nil
}

func (inst *instance) Suspend(context.Context) error {
	return fmt.Errorf("suspend EC2 Spot instance %q: one-time Spot requests terminate on interruption: %w", inst.ID(), errors.ErrUnsupported)
}

func (inst *instance) Resume(context.Context) error {
	return fmt.Errorf("resume EC2 Spot instance %q: one-time Spot requests terminate on interruption: %w", inst.ID(), errors.ErrUnsupported)
}

func (inst *instance) Terminate(ctx context.Context) error {
	if err := terminateInstance(ctx, inst.cfg, string(inst.ID())); err != nil {
		return fmt.Errorf("terminate EC2 Spot instance %q in %s: %w", inst.ID(), inst.cfg.Region, err)
	}
	return nil
}

func (inst *instance) CreateImage(ctx context.Context, name, description string) (spotsh.Image, error) {
	image, err := providerec2.CaptureImage(ctx, inst.cfg, inst.ID(), name, description)
	if err != nil {
		return nil, err
	}
	return image, nil
}

// ListInstances returns the spotsh-managed instances in the specified region.
func (*Provider) ListInstances(ctx context.Context, region provider.RegionID) ([]spotsh.Instance, error) {
	cfg, err := regionalConfig(ctx, region)
	if err != nil {
		return nil, err
	}
	var instances []spotsh.Instance
	batch := &instanceDetailBatch{}
	for description, err := range managedInstances(ctx, cfg, "") {
		if err != nil {
			return nil, err
		}
		instances = append(instances, &instance{
			cfg: cfg, description: description, detailBatch: batch, detailIndex: len(batch.descriptions),
		})
		batch.descriptions = append(batch.descriptions, description)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return instances, nil
}

// LookupInstance returns a spotsh-managed instance by exact ID in the specified region.
func (*Provider) LookupInstance(ctx context.Context, region provider.RegionID, id spotsh.InstanceID) (spotsh.Instance, error) {
	if id == "" {
		return nil, errMissingInstanceID
	}
	cfg, err := regionalConfig(ctx, region)
	if err != nil {
		return nil, err
	}
	description, err := findManagedInstance(ctx, cfg, id)
	if err != nil {
		return nil, err
	}
	return &instance{cfg: cfg, description: description}, nil
}

func findManagedInstance(ctx context.Context, cfg aws.Config, id spotsh.InstanceID) (types.Instance, error) {
	for description, err := range managedInstances(ctx, cfg, id) {
		if err != nil {
			return types.Instance{}, fmt.Errorf("look up EC2 instance %q: %w", id, err)
		}
		return description, nil
	}
	if err := ctx.Err(); err != nil {
		return types.Instance{}, err
	}
	return types.Instance{}, fmt.Errorf("EC2 instance %q in %s: %w", id, cfg.Region, errInstanceNotFound)
}

// An instance-id filter allows the exact lookup to use the ownership marker
// and paginate the same way as regional discovery.
func managedInstances(ctx context.Context, cfg aws.Config, id spotsh.InstanceID) iter.Seq2[types.Instance, error] {
	return func(yield func(types.Instance, error) bool) {
		filters := []types.Filter{{Name: aws.String("tag-key"), Values: []string{managedInstanceTag}}}
		if id != "" {
			filters = append(filters, types.Filter{Name: aws.String("instance-id"), Values: []string{string(id)}})
		}
		pages := ec2.NewDescribeInstancesPaginator(ec2.NewFromConfig(cfg), &ec2.DescribeInstancesInput{
			Filters: filters, MaxResults: aws.Int32(1000),
		})
		seenTokens := make(map[string]struct{})
		for pages.HasMorePages() {
			page, err := pages.NextPage(ctx)
			if err != nil {
				yield(types.Instance{}, fmt.Errorf("describe managed EC2 instances in %s: %w", cfg.Region, err))
				return
			}
			for _, reservation := range page.Reservations {
				for _, description := range reservation.Instances {
					if !slices.ContainsFunc(description.Tags, func(tag types.Tag) bool {
						return aws.ToString(tag.Key) == managedInstanceTag
					}) {
						continue
					}
					instanceID := aws.ToString(description.InstanceId)
					if instanceID == "" {
						yield(types.Instance{}, fmt.Errorf("describe managed EC2 instances in %s: EC2 returned an instance without an ID", cfg.Region))
						return
					}
					if (id == "" || instanceID == string(id)) && !yield(description, nil) {
						return
					}
				}
			}
			if token := aws.ToString(page.NextToken); token != "" {
				if _, seen := seenTokens[token]; seen {
					yield(types.Instance{}, fmt.Errorf("describe managed EC2 instances in %s: EC2 repeated a pagination token", cfg.Region))
					return
				}
				seenTokens[token] = struct{}{}
			}
		}
	}
}
