/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/lambdamicrovms"
	"github.com/aws/aws-sdk-go-v2/service/lambdamicrovms/types"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider"
)

var instanceID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]*$`)

func instanceDir(region provider.RegionID, id spotsh.InstanceID) (string, error) {
	if !instanceID.MatchString(string(id)) {
		return "", fmt.Errorf("%w %q", errInvalidInstanceID, id)
	}
	dir, err := regionalDir(region)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, string(id)), nil
}

// A real directory records ownership independently of the SSH identity file.
func managedInstanceDir(region provider.RegionID, id spotsh.InstanceID) (string, error) {
	dir, err := instanceDir(region, id)
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) || (err == nil && !info.IsDir()) {
		return "", fmt.Errorf("MicroVM %q in %s: %w", id, region, errUnmanagedInstance)
	}
	return dir, err
}

// ListInstances checks each locally managed MicroVM in the requested region.
// Lambda lacks per-instance tags. ListMicrovms can include unrelated launches of
// the same image, so the SSH key directories identify which IDs to check.
// GetMicrovm supplies the current state even if the key itself is missing.
func (*Provider) ListInstances(ctx context.Context, region provider.RegionID) ([]spotsh.Instance, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := regionalDir(region)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	cfg, err := regionalConfig(ctx, region)
	if err != nil {
		return nil, err
	}
	client := lambdamicrovms.NewFromConfig(cfg)
	var instances []spotsh.Instance
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !entry.IsDir() || !instanceID.MatchString(entry.Name()) {
			continue
		}
		id := spotsh.InstanceID(entry.Name())
		vm, err := getMicrovm(ctx, client, id)
		if apiErrorIs(err, "ResourceNotFoundException") {
			// The record may belong to another account or the new VM may not be visible yet.
			continue
		}
		if err != nil {
			return nil, err
		}
		switch vm.State {
		case types.MicrovmStateTerminated:
			if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
				return nil, fmt.Errorf("remove terminated MicroVM %q record in %s: %w", id, region, err)
			}
		case types.MicrovmStateTerminating:
			continue
		default:
			instances = append(instances, newInstance(client, region, id, spotsh.ImageID(aws.ToString(vm.ImageArn)), vm.State))
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return instances, nil
}

// LookupInstance retrieves one managed MicroVM by its exact ID.
func (*Provider) LookupInstance(ctx context.Context, region provider.RegionID, id spotsh.InstanceID) (spotsh.Instance, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := managedInstanceDir(region, id); err != nil {
		return nil, err
	}
	cfg, err := regionalConfig(ctx, region)
	if err != nil {
		return nil, err
	}
	client := lambdamicrovms.NewFromConfig(cfg)
	vm, err := getMicrovm(ctx, client, id)
	if err != nil {
		return nil, err
	}
	return newInstance(client, region, id, spotsh.ImageID(aws.ToString(vm.ImageArn)), vm.State), nil
}

func getMicrovm(ctx context.Context, client *lambdamicrovms.Client, id spotsh.InstanceID) (*lambdamicrovms.GetMicrovmOutput, error) {
	vm, err := client.GetMicrovm(ctx, &lambdamicrovms.GetMicrovmInput{MicrovmIdentifier: aws.String(string(id))})
	if err != nil {
		return nil, fmt.Errorf("get MicroVM %q: %w", id, err)
	}
	if aws.ToString(vm.MicrovmId) != string(id) {
		return nil, fmt.Errorf("get MicroVM %q: %w", id, errMismatchedInstanceID)
	}
	return vm, nil
}

func (*Instance) Details(context.Context) (string, error) {
	return "", nil
}

// ListExtras accepts nil options because MicroVMs have no extra inventory sections.
func (*Provider) ListExtras(_ context.Context, _ provider.RegionID, args provider.ListArgs) (string, error) {
	if args != nil {
		return "", fmt.Errorf("%w, got %T", errListArgsType, args)
	}
	return "", nil
}
