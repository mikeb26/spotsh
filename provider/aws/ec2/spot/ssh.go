/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/mikeb26/spotsh"
	providerec2 "github.com/mikeb26/spotsh/provider/aws/ec2"
	"github.com/mikeb26/spotsh/ssh"
)

// PrepareInstanceSSH connects the legacy selector's regional configuration
// and instance ID to the Spot instance's SSH preparation.
func PrepareInstanceSSH(ctx context.Context, cfg aws.Config, id spotsh.InstanceID) (ssh.Destination, error) {
	inst := instance{cfg: cfg, description: types.Instance{InstanceId: aws.String(string(id))}}
	return inst.PrepareSSH(ctx)
}

type sshReadiness struct {
	probe               func(context.Context, ssh.Destination, io.Writer) (bool, error)
	externalIP          func(context.Context) (string, error)
	addressPollInterval time.Duration
	progress            io.Writer
}

// PrepareSSH waits until the instance's direct SSH destination is reachable.
func (inst *instance) PrepareSSH(ctx context.Context) (ssh.Destination, error) {
	return inst.prepareSSH(ctx, sshReadiness{
		probe: ssh.Probe, externalIP: providerec2.ExternalIP,
		addressPollInterval: time.Second, progress: os.Stderr,
	})
}

func (inst *instance) prepareSSH(ctx context.Context, readiness sshReadiness) (ssh.Destination, error) {
	id := inst.ID()
	if id == "" {
		return ssh.Destination{}, errMissingInstanceID
	}
	description, err := inst.waitForPublicAddress(ctx, readiness.addressPollInterval)
	if err != nil {
		return ssh.Destination{}, err
	}
	user := ""
	for _, tag := range description.Tags {
		if aws.ToString(tag.Key) == managedInstanceTag {
			user = aws.ToString(tag.Value)
			break
		}
	}
	if user == "" {
		return ssh.Destination{}, fmt.Errorf("missing SSH user tag on EC2 instance %s", id)
	}
	keys, err := providerec2.LookupKeysWithContext(ctx, inst.cfg)
	if err != nil {
		return ssh.Destination{}, fmt.Errorf("look up SSH key for EC2 instance %s: %w", id, err)
	}
	key := ""
	for _, item := range keys.Keys {
		if item.Name == aws.ToString(description.KeyName) {
			key = item.LocalKeyFile
			break
		}
	}
	if key == "" {
		return ssh.Destination{}, fmt.Errorf("could not find local SSH key for EC2 instance %s", id)
	}
	dest := directSSHDestination(aws.ToString(description.PublicIpAddress), user, key)
	timedOut, err := readiness.probe(ctx, dest, readiness.progress)
	if timedOut && len(description.SecurityGroups) > 0 {
		group := aws.ToString(description.SecurityGroups[0].GroupId)
		if group != "" {
			fmt.Fprintf(readiness.progress, "Checking or adding SSH ingress rule for security group %s...\n", group)
			ip, ingressErr := readiness.externalIP(ctx)
			if ingressErr == nil {
				ingressErr = providerec2.EnsureSSHIngress(ctx, inst.cfg, group, ip)
			}
			if ingressErr != nil {
				return ssh.Destination{}, fmt.Errorf("SSH probe for EC2 instance %s: %w, check ingress on %s: %w", id, err, group, ingressErr)
			}
			_, err = readiness.probe(ctx, dest, readiness.progress)
		}
	}
	if err != nil {
		return ssh.Destination{}, fmt.Errorf("failed to open SSH port on EC2 instance %s: %w", id, err)
	}
	return dest, nil
}

func (inst *instance) waitForPublicAddress(ctx context.Context, retryInterval time.Duration) (types.Instance, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	id := inst.ID()
	for {
		description, err := findManagedInstance(ctx, inst.cfg, id)
		if err == nil {
			if description.State == nil || description.State.Name == "" {
				return types.Instance{}, fmt.Errorf("EC2 instance %s has no reported state", id)
			}
			switch description.State.Name {
			case types.InstanceStateNamePending, types.InstanceStateNameRunning:
				if aws.ToString(description.PublicIpAddress) != "" {
					return description, nil
				}
			default:
				return types.Instance{}, fmt.Errorf("EC2 instance %s is %s", id, description.State.Name)
			}
		} else if !errors.Is(err, errInstanceNotFound) {
			return types.Instance{}, fmt.Errorf("waiting for the public IP of EC2 instance %s: %w", id, err)
		}
		// EC2 can return a new instance ID before its ownership tag or address is visible.
		select {
		case <-ctx.Done():
			return types.Instance{}, fmt.Errorf("waiting for the public IP of EC2 instance %s: %w", id, ctx.Err())
		case <-time.After(retryInterval):
		}
	}
}

// SSHDestination builds the direct destination from the legacy result fields.
func (result *LaunchEc2SpotResult) SSHDestination() ssh.Destination {
	return directSSHDestination(result.PublicIp, result.User, result.LocalKeyFile)
}

func directSSHDestination(host, user, key string) ssh.Destination {
	return ssh.Destination{
		Host:         host,
		User:         user,
		IdentityFile: key,
		Options:      []string{"StrictHostKeyChecking=no", "UserKnownHostsFile=/dev/null"},
	}
}
