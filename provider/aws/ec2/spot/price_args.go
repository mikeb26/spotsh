/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import (
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/mikeb26/spotsh/provider"
)

// PriceArgs selects instance types, zones, and sort order for an EC2 Spot
// pricing report. An empty type list uses the provider's defaults.
type PriceArgs struct {
	InstanceTypes []types.InstanceType
	AllAZs        bool
	SortVCPU      bool
}

var _ provider.PriceArgs = (*PriceArgs)(nil)

// ProviderID identifies the provider that accepts these arguments.
func (*PriceArgs) ProviderID() provider.ProviderID {
	return ID
}
