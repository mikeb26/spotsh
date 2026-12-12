/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import (
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/mikeb26/spotsh/provider"
)

// settings holds the user's saved EC2 Spot preferences. Empty fields defer
// to the provider's defaults.
type settings struct {
	DefaultRegion    provider.RegionID            `json:",omitempty"`
	InstanceTypes    []types.InstanceType         `json:",omitempty"`
	KeyPairs         map[provider.RegionID]string `json:",omitempty"`
	SecurityGroups   map[provider.RegionID]string `json:",omitempty"`
	MaxSpotPrice     string                       `json:",omitempty"`
	RootVolSizeInGiB int32                        `json:",omitempty"`
}
