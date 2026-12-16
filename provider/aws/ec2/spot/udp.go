/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"

	providerec2 "github.com/mikeb26/spotsh/provider/aws/ec2"
)

// PrepareUDP allows UDP ingress from the caller and returns the public endpoint.
func (inst *instance) PrepareUDP(ctx context.Context, port uint16) (string, error) {
	return inst.prepareUDP(ctx, port, providerec2.ExternalIP, time.Second)
}

func (inst *instance) prepareUDP(ctx context.Context, port uint16, externalIP func(context.Context) (string, error), retryInterval time.Duration) (string, error) {
	id := inst.ID()
	if id == "" {
		return "", errMissingInstanceID
	}
	description, err := inst.waitForPublicAddress(ctx, retryInterval)
	if err != nil {
		return "", err
	}
	group := ""
	if len(description.SecurityGroups) > 0 {
		group = aws.ToString(description.SecurityGroups[0].GroupId)
	}
	if group == "" {
		return "", fmt.Errorf("EC2 instance %s needs a security group for UDP ingress", id)
	}
	ip, err := externalIP(ctx)
	if err != nil {
		return "", fmt.Errorf("get caller's public IP for UDP ingress: %w", err)
	}
	if err := providerec2.EnsureUDPIngress(ctx, inst.cfg, group, ip, port); err != nil {
		return "", fmt.Errorf("ensure UDP port %d ingress on security group %s: %w", port, group, err)
	}
	return net.JoinHostPort(aws.ToString(description.PublicIpAddress), strconv.Itoa(int(port))), nil
}
