/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import (
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/mikeb26/spotsh/provider"
)

// LaunchArgs supplies EC2 Spot overrides for a single launch. Zero values
// inherit saved settings or provider defaults.
type LaunchArgs struct {
	AmiName          string
	KeyPair          string
	SecurityGroupId  string
	AttachRoleName   string
	InitCmd          string
	InstanceTypes    []types.InstanceType
	AzNames          []string
	MaxSpotPrice     string
	User             string
	RootVolSizeInGiB int32
}

var _ provider.LaunchArgs = (*LaunchArgs)(nil)

// ProviderID identifies the provider that accepts these arguments.
func (*LaunchArgs) ProviderID() provider.ProviderID {
	return ID
}
