/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import (
	"flag"

	"github.com/mikeb26/spotsh/provider"
	ec2spot "github.com/mikeb26/spotsh/provider/aws/ec2/spot"
)

func bindSpotListFlags(f *flag.FlagSet) func(bool) provider.ListArgs {
	keys := f.Bool("keys", false, "Display EC2 key pairs")
	vpcs := f.Bool("vpcs", false, "Display VPCs")
	return func(all bool) provider.ListArgs {
		return &ec2spot.ListArgs{Keys: all || *keys, VPCs: all || *vpcs}
	}
}

func bindSpotPriceFlags(f *flag.FlagSet) provider.PriceArgs {
	args := &ec2spot.PriceArgs{}
	f.Func("types", "Comma-separated instance types (uses saved types when omitted)", func(value string) error {
		args.InstanceTypes = string2iTypeSlice(value)
		return nil
	})
	f.BoolVar(&args.AllAZs, "all-azs", false, "Display spot prices for all availability zones")
	f.BoolVar(&args.SortVCPU, "sort-vcpu", false, "Sort by per-vCPU spot price")
	return args
}
