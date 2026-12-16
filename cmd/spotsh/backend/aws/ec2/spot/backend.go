/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import (
	"github.com/mikeb26/spotsh/cmd/spotsh/backend"
	ec2spot "github.com/mikeb26/spotsh/provider/aws/ec2/spot"
)

// ID is the provider ID used for CLI selection.
const ID = ec2spot.ID

// New pairs the EC2 Spot provider with its CLI flags.
func New() backend.Backend {
	return backend.Backend{
		Provider:        ec2spot.New(),
		BindLaunchFlags: bindSpotLaunchFlags,
		BindListFlags:   bindSpotListFlags,
		BindPriceFlags:  bindSpotPriceFlags,
	}
}
