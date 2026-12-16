/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/mikeb26/spotsh/provider"
	providerec2 "github.com/mikeb26/spotsh/provider/aws/ec2"
)

// ListExtras formats the selected regional key pairs and VPCs.
func (*Provider) ListExtras(ctx context.Context, region provider.RegionID, args provider.ListArgs) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if args == nil {
		return "", nil
	}
	opts, ok := args.(*ListArgs)
	if !ok {
		return "", fmt.Errorf("%w, got %T", errListArgsType, args)
	}
	if opts == nil || (!opts.Keys && !opts.VPCs) {
		return "", nil
	}
	cfg, err := regionalConfig(ctx, region)
	if err != nil {
		return "", err
	}

	var keys providerec2.LookupKeysResult
	var vpcs providerec2.LookupVpcSgsResult
	var keyErr, vpcErr error
	if opts.Keys {
		keys, keyErr = lookupInventoryKeys(ctx, cfg)
	}
	if opts.VPCs {
		vpcs, vpcErr = providerec2.LookupVpcSecurityGroupsWithContext(ctx, cfg)
		if vpcErr != nil {
			vpcErr = fmt.Errorf("look up VPCs and security groups in %s: %w", cfg.Region, vpcErr)
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	var out strings.Builder
	if vpcErr == nil && len(vpcs.Vpcs) > 0 {
		fmt.Fprintln(&out, "VPCs:")
		for _, id := range slices.Sorted(maps.Keys(vpcs.Vpcs)) {
			vpc := vpcs.Vpcs[id]
			fmt.Fprintf(&out, "  %s", id)
			if vpc.Default {
				fmt.Fprint(&out, " (default)")
			}
			fmt.Fprintln(&out)
			for _, groupID := range slices.Sorted(maps.Keys(vpc.Sgs)) {
				fmt.Fprintf(&out, "    Security group: %s  %s\n", groupID, vpc.Sgs[groupID].Name)
			}
		}
	}
	if len(keys.Keys) > 0 {
		fmt.Fprintln(&out, "Keys:")
		for _, id := range slices.Sorted(maps.Keys(keys.Keys)) {
			key := keys.Keys[id]
			fmt.Fprintf(&out, "  %s  %s\n", id, key.Name)
			if key.LocalKeyFile != "" {
				fmt.Fprintf(&out, "    Local key file: %s\n", key.LocalKeyFile)
			}
		}
	}
	if err := errors.Join(keyErr, vpcErr); err != nil {
		return out.String(), &InventoryEnrichmentError{err: err}
	}
	return out.String(), nil
}
