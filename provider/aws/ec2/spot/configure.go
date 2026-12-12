/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import (
	"bufio"
	"cmp"
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	spotconfig "github.com/mikeb26/spotsh/internal/config"
	"github.com/mikeb26/spotsh/provider"
	spotec2 "github.com/mikeb26/spotsh/provider/aws/ec2"
	"github.com/mikeb26/spotsh/vpn"
)

// Configure edits Spot settings and saves them after all prompts complete.
// A region hint selects the region to edit for this session.
func (p *Provider) Configure(ctx context.Context, regionHint provider.RegionID, in io.Reader, out io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if regionHint == "all" {
		return fmt.Errorf("expected a single EC2 region, got %q", regionHint)
	}
	file, err := p.settingsFile()
	if err != nil {
		return err
	}
	saved, err := file.Load()
	if err != nil {
		return err
	}

	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return err
	}
	input, ok := in.(*bufio.Reader)
	if !ok {
		input = bufio.NewReader(in)
	}
	editor := settingsEditor{ctx: ctx, in: input, out: out}

	if regionHint != "" {
		if _, err := fmt.Fprintf(out, "Editing EC2 Spot settings in %s (--region).\n", regionHint); err != nil {
			return err
		}
	}
	currentDefault := cmp.Or(saved.DefaultRegion, provider.RegionID(cfg.Region), "none configured")
	regionAnswer, err := editor.prompt("Default region [%s] (Enter to keep, - to use the AWS default): ", currentDefault)
	if err != nil {
		return err
	}
	defaultRegion := saved.DefaultRegion
	var newDefault provider.RegionID
	switch regionAnswer {
	case "":
	case "-":
		defaultRegion = ""
	default:
		defaultRegion = provider.RegionID(regionAnswer)
		newDefault = defaultRegion
	}
	region := cmp.Or(regionHint, defaultRegion, provider.RegionID(cfg.Region))
	if err := validateRegions(ctx, cfg, region, newDefault); err != nil {
		return err
	}
	cfg.Region = string(region)
	if _, err := fmt.Fprintf(out, "Setting preferences for %s in %s...\n", p.ID(), region); err != nil {
		return err
	}

	defaults := saved.launchDefaults(region)
	instanceTypes, err := editor.editInstanceTypes(defaults.InstanceTypes)
	if err != nil {
		return err
	}
	key, err := editor.editKeyPair(cfg, defaults.KeyPair)
	if err != nil {
		return err
	}
	group, err := editor.editSecurityGroup(cfg, defaults.SecurityGroupId)
	if err != nil {
		return err
	}
	price, err := editor.edit("max spot price", "$"+defaults.MaxSpotPrice+"/hour")
	if err != nil {
		return err
	}
	price, _, _ = strings.Cut(strings.TrimPrefix(price, "$"), "/")
	price = strings.TrimSpace(price)

	size, err := editor.edit("root volume size in GiB", strconv.FormatInt(int64(defaults.RootVolSizeInGiB), 10))
	if err != nil {
		return err
	}
	var rootSize int64
	if size != "" {
		rootSize, err = strconv.ParseInt(size, 10, 32)
		if err != nil {
			return fmt.Errorf("invalid root volume size: %w", err)
		}
	}

	// Merge only the answers the user supplied. Another session may have
	// saved changes while we were prompting.
	if err := file.Update(func(latest *settings) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if regionAnswer != "" {
			latest.DefaultRegion = defaultRegion
		}
		if len(instanceTypes) != 0 {
			latest.InstanceTypes = instanceTypes
		}
		if key != "" {
			if latest.KeyPairs == nil {
				latest.KeyPairs = make(map[provider.RegionID]string)
			}
			latest.KeyPairs[region] = key
		}
		if group != "" {
			if latest.SecurityGroups == nil {
				latest.SecurityGroups = make(map[provider.RegionID]string)
			}
			latest.SecurityGroups[region] = group
		}
		if price != "" {
			latest.MaxSpotPrice = price
		}
		if size != "" {
			latest.RootVolSizeInGiB = int32(rootSize)
		}
		return nil
	}); err != nil {
		return err
	}

	dir, err := spotconfig.Dir()
	if err == nil {
		err = vpn.SetupClientKeys(dir)
	}
	if err != nil {
		fmt.Fprintf(out, "\nWarning: failed to set up VPN client keys. Install WireGuard and re-run the EC2 Spot editor to use VPN: %v\n", err)
	}
	return nil
}

type settingsEditor struct {
	ctx context.Context
	in  *bufio.Reader
	out io.Writer
}

func (e settingsEditor) prompt(format string, args ...any) (string, error) {
	if err := e.ctx.Err(); err != nil {
		return "", err
	}
	if _, err := fmt.Fprintf(e.out, format, args...); err != nil {
		return "", err
	}
	line, err := e.in.ReadString('\n')
	if contextErr := e.ctx.Err(); contextErr != nil {
		return "", contextErr
	}
	if err == io.EOF && len(line) > 0 {
		err = nil
	}
	return strings.TrimSpace(line), err
}

func (e settingsEditor) confirmChange(label, current string) (bool, error) {
	answer, err := e.prompt("Default %s: %s Change? (Y/N) [N]: ", label, current)
	return strings.HasPrefix(strings.ToUpper(answer), "Y"), err
}

func (e settingsEditor) edit(label, current string) (string, error) {
	change, err := e.confirmChange(label, current)
	if err != nil || !change {
		return "", err
	}
	return e.prompt("  Enter preferred %s [%s]: ", label, current)
}

func (e settingsEditor) editInstanceTypes(defaults []types.InstanceType) ([]types.InstanceType, error) {
	typeNames := make([]string, len(defaults))
	for i, instanceType := range defaults {
		typeNames[i] = string(instanceType)
	}
	current := strings.Join(typeNames, ",")
	change, err := e.confirmChange("instance types", current)
	if err != nil || !change {
		return nil, err
	}
	if _, err := fmt.Fprintln(e.out, "  See https://aws.amazon.com/ec2/instance-types/ for the instance types."); err != nil {
		return nil, err
	}
	value, err := e.prompt("  Enter preferred instance types [%s]: ", current)
	if err != nil {
		return nil, err
	}
	var instanceTypes []types.InstanceType
	for name := range strings.SplitSeq(value, ",") {
		if name = strings.TrimSpace(name); name != "" {
			instanceTypes = append(instanceTypes, types.InstanceType(name))
		}
	}

	return instanceTypes, nil
}

func (e settingsEditor) editKeyPair(cfg aws.Config, current string) (string, error) {
	if current == "" {
		current = spotec2.GetDefaultKeyName(cfg)
	}
	change, err := e.confirmChange("keypair", current)
	if err != nil || !change {
		return "", err
	}
	keys, err := spotec2.LookupKeysWithContext(e.ctx, cfg)
	if err != nil {
		return "", err
	}
	for _, id := range slices.Sorted(maps.Keys(keys.Keys)) {
		key := keys.Keys[id]
		if _, err := fmt.Fprintf(e.out, "    %s (%s)\n", key.Name, cmp.Or(key.LocalKeyFile, "<not present>")); err != nil {
			return "", err
		}
	}
	return e.prompt("  Enter preferred keypair [%s]: ", current)
}

func (e settingsEditor) editSecurityGroup(cfg aws.Config, current string) (string, error) {
	if current == "" {
		var err error
		current, err = spotec2.GetDefaultSecurityGroupID(e.ctx, ec2.NewFromConfig(cfg))
		if err != nil {
			if e.ctx.Err() != nil {
				return "", e.ctx.Err()
			}
			current = "<none>"
		}
	}
	change, err := e.confirmChange("security group id", current)
	if err != nil || !change {
		return "", err
	}
	groups, err := spotec2.LookupVpcSecurityGroupsWithContext(e.ctx, cfg)
	if err != nil {
		return "", err
	}
	for _, id := range slices.Sorted(maps.Keys(groups.Vpcs)) {
		vpc := groups.Vpcs[id]
		if _, err := fmt.Fprintf(e.out, "    VPC %s (default: %t)\n", id, vpc.Default); err != nil {
			return "", err
		}
		for _, groupID := range slices.Sorted(maps.Keys(vpc.Sgs)) {
			if _, err := fmt.Fprintf(e.out, "      %s\n", groupID); err != nil {
				return "", err
			}
		}
	}
	return e.prompt("  Enter preferred security group id [%s]: ", current)
}
