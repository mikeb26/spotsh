/* Copyright © 2022-2024,2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/internal/config"
	"github.com/mikeb26/spotsh/provider"
	"github.com/mikeb26/spotsh/provider/aws/ec2"
	"github.com/mikeb26/spotsh/provider/aws/ec2/spot"
	"github.com/mikeb26/spotsh/ssh"
)

func (c *cli) infoMain(args []string) error {

	var instances, vpcs, images, keys, all bool
	f := c.flagSet("spotsh info")
	f.BoolVar(&instances, "instances", true, "Display spot shell instances")
	f.BoolVar(&vpcs, "vpcs", false, "Display VPCs")
	f.BoolVar(&images, "images", false, "Display AMIs")
	f.BoolVar(&keys, "keys", false, "Display keys")
	f.BoolVar(&all, "all", false, "Display all")

	err := f.Parse(args)
	if err != nil {
		return err
	}

	if all {
		instances = true
		vpcs = true
		images = true
		keys = true
	}

	if !instances && !vpcs && !keys && !images {
		return nil
	}
	awsCfg, err := c.legacyAWSConfig(true, true)
	if err != nil {
		return err
	}

	if instances {
		launchResults, err := spot.LookupEc2Spot(context.Background(), awsCfg,
			ec2.DefaultTagPrefix)
		if err != nil {
			return fmt.Errorf("Failed to lookup instance: %w", err)
		}

		if len(launchResults) == 0 {
			fmt.Printf("No spot shell instances running\n")
		} else {
			fmt.Printf("Spot shell instances:\n")
			for idx, lr := range launchResults {
				fmt.Printf("\tInstance[%v]:\n", idx)
				fmt.Printf("\t\tId: %v\n\t\tPublicIp: %v\n\t\tUser: %v\n",
					lr.InstanceId, lr.PublicIp, lr.User)
				if lr.LocalKeyFile == "" {
					lr.LocalKeyFile = "<not present>"
				}
				fmt.Printf("\t\tType: %v\n", lr.InstanceType)
				fmt.Printf("\t\tImageId: %v\n", lr.ImageId)
				fmt.Printf("\t\tLocalKeyFile: %v\n", lr.LocalKeyFile)
				fmt.Printf("\t\tCurrentPrice: $%v/hr\n", lr.CurrentPrice)
				fmt.Printf("\t\tAZName: %v\n", lr.AzName)
				fmt.Printf("\t\tDNSName: %v\n", lr.DnsName)
				fmt.Printf("\t\tOs: %v\n", lr.Os.String())
			}
		}
	}

	if vpcs {
		vpcSgResults, err := ec2.LookupVpcSecurityGroups(awsCfg)
		if err != nil {
			return fmt.Errorf("Failed to lookup security groups: %w", err)
		}
		fmt.Printf("Vpcs:\n")
		idx := 0
		for vpcId, vpc := range vpcSgResults.Vpcs {
			fmt.Printf("\tVpc[%v]:\n", idx)
			fmt.Printf("\t\tId: %v\n", vpcId)
			fmt.Printf("\t\tDefault: %v\n", vpc.Default)
			fmt.Printf("\t\tSecurityGroups:\n")
			idx2 := 0
			for sgId, sg := range vpc.Sgs {
				fmt.Printf("\t\t\tSG[%v]:\n", idx2)
				fmt.Printf("\t\t\t\tId: %v\n", sgId)
				fmt.Printf("\t\t\t\tName: %v\n", sg.Name)
				idx2++
			}
			idx++
		}
	}

	if keys {
		keyResults, err := ec2.LookupKeys(awsCfg)
		if err != nil {
			return fmt.Errorf("Failed to lookup keys: %w", err)
		}
		fmt.Printf("Keys:\n")
		idx := 0
		for keyId, key := range keyResults.Keys {
			fmt.Printf("\tKey[%v]:\n", idx)
			fmt.Printf("\t\tId: %v\n", keyId)
			fmt.Printf("\t\tName: %v\n", key.Name)
			if key.LocalKeyFile != "" {
				fmt.Printf("\t\tLocal: %v\n", key.LocalKeyFile)
			}
			idx++
		}
	}

	if images {
		imageResults, err := ec2.LookupImages(awsCfg)
		if err != nil {
			return fmt.Errorf("Failed to lookup images: %w", err)
		}
		fmt.Printf("Images:\n")
		idx := 0
		for imageId, image := range imageResults.Images {
			fmt.Printf("\tImages[%v]:\n", idx)
			fmt.Printf("\t\tId: %v\n", imageId)
			fmt.Printf("\t\tName: %v\n", image.Name)
			fmt.Printf("\t\tOwnership: %v\n", image.Ownership)
			idx++
		}
	}

	return nil
}

func (c *cli) launchMain(args []string) error {
	var flags launchFlags
	f := c.launchFlagSet(&flags)
	if err := f.Parse(args); err != nil {
		return err
	}

	usesAMI := flags.AmiId != "" || flags.AmiName != ""
	if flags.AmiId != "" && flags.AmiName != "" {
		return errConflictingAMIFlags
	}
	if usesAMI && flags.osName != "" {
		return errConflictingOSAndAMIFlags
	}
	if !usesAMI && flags.User != "" {
		return errUnexpectedUserFlag
	}
	if flags.osName != "" {
		flags.Os = spotsh.OsFromString(flags.osName)
		if flags.Os == spotsh.OsInvalid {
			var message strings.Builder
			fmt.Fprintf(&message, "unrecognized OS '%v'. Known OS are below:\n", flags.osName)
			for _, known := range flags.Os.Values() {
				fmt.Fprintf(&message, "\t%v\n", known.String())
			}
			return errors.New(message.String())
		}
	}

	awsCfg, err := c.legacyAWSConfig(false, true)
	if err != nil {
		return err
	}
	defaults, err := newLaunchArgsFromSettings(provider.RegionID(awsCfg.Region))
	if err != nil {
		return err
	}

	launchArgs := &flags.LaunchEc2SpotArgs
	if flags.osName == "" {
		launchArgs.Os = defaults.Os
	}
	launchArgs.RootVolSizeInGiB = defaults.RootVolSizeInGiB
	launchArgs.KeyPair = defaults.KeyPair
	launchArgs.SecurityGroupId = defaults.SecurityGroupId
	launchArgs.InstanceTypes = defaults.InstanceTypes
	launchArgs.MaxSpotPrice = defaults.MaxSpotPrice
	f.Visit(func(option *flag.Flag) {
		switch option.Name {
		case "key":
			launchArgs.KeyPair = flags.keyPair
		case "sgid":
			launchArgs.SecurityGroupId = flags.securityGroup
		case "types":
			launchArgs.InstanceTypes = string2iTypeSlice(flags.typeList)
		case "spotprice":
			launchArgs.MaxSpotPrice = flags.maxPrice
		}
	})
	launchArgs.AzNames = string2StringSlice(flags.azList)
	if usesAMI && launchArgs.User == "" {
		amiUser, err := ec2.GetAmiUser(awsCfg, launchArgs.AmiId, launchArgs.AmiName)
		if err != nil || amiUser == "" {
			return errMissingAMIUserFlag
		}
		launchArgs.User = amiUser
	}

	launchResult, err := spot.LaunchEc2Spot(c.ctx, awsCfg, launchArgs)
	if err != nil {
		return err
	}
	fmt.Printf("Launched %v (%v@%v)\n", launchResult.InstanceId, launchResult.User, launchResult.PublicIp)
	return nil
}

func string2iTypeSlice(iTypeList string) []types.InstanceType {
	iTypes := make([]types.InstanceType, 0)

	for _, iType := range strings.Split(iTypeList, ",") {
		if iType == "" {
			continue
		}
		iTypes = append(iTypes, types.InstanceType(iType))
	}

	return iTypes
}

func string2StringSlice(strList string) []string {
	strs := make([]string, 0)

	for _, str := range strings.Split(strList, ",") {
		str = strings.TrimSpace(str)
		if str == "" {
			continue
		}
		strs = append(strs, str)
	}

	return strs
}

func (c *cli) terminateMain(args []string) error {
	id, _, err := c.parseInstanceArgs("spotsh terminate", args)
	if err != nil {
		return err
	}
	awsCfg, err := c.legacyAWSConfig(false, true)
	if err != nil {
		return err
	}
	selectedInstance, err := selectOrLaunch(awsCfg, false, id)
	if err != nil {
		return err
	}

	needVpnTeardown, err := spot.GetTagValue(awsCfg, selectedInstance.InstanceId,
		ec2.DefaultTagPrefix+"."+ec2.VpnTagSuffix)
	if err != nil {
		return fmt.Errorf("Failed to get vpn tag value: %w", err)
	}
	if needVpnTeardown == "true" {
		err = stopVpnClient(awsCfg, selectedInstance)
		if err != nil {
			return err
		}
	}

	return spot.TerminateInstance(awsCfg, selectedInstance.InstanceId)
}

func (c *cli) sshMain(args []string) error {
	return c.sshCommon(false, args)
}

func (c *cli) scpMain(args []string) error {
	dest, args, err := c.prepareDestination("spotsh scp", false, args)
	if err != nil {
		return err
	}

	if err := ssh.ExecSCP(dest, args, os.Stdout); err != nil {
		return fmt.Errorf("failed to exec scp: %w", err)
	}

	return nil
}

func (c *cli) imageMain(args []string) error {
	var name, desc, instanceId string
	f := c.flagSet("spotsh image")
	f.StringVar(&name, "name", "", "The name of the AMI to be created")
	f.StringVar(&desc, "desc", "", "The description of the AMI to be created")
	f.StringVar(&instanceId, "instance-id", "", "EC2 instance id")

	err := f.Parse(args)
	if err != nil {
		return fmt.Errorf("Failed to create AMI: %w", err)
	}

	if name == "" {
		return errMissingAMINameFlag
	}

	awsCfg, err := c.legacyAWSConfig(false, true)
	if err != nil {
		return err
	}
	selectedInstance, err := selectOrLaunch(awsCfg, false, instanceId)
	if err != nil {
		return err
	}

	amiId, err := ec2.CreateImage(awsCfg, selectedInstance.InstanceId, name,
		desc)
	if err != nil {
		return fmt.Errorf("Failed to create AMI: %w", err)
	}

	fmt.Printf("Created AMI %v from instance %v\n", amiId,
		selectedInstance.InstanceId)

	return nil
}

func (c *cli) prepareDestination(cmdName string, canLaunch bool, args []string) (ssh.Destination, []string, error) {
	id, args, err := c.parseInstanceArgs(cmdName, args)
	if err != nil {
		return ssh.Destination{}, nil, err
	}
	awsCfg, err := c.legacyAWSConfig(false, true)
	if err != nil {
		return ssh.Destination{}, nil, err
	}
	selectedInstance, err := selectShell(awsCfg, canLaunch, id)
	if err != nil {
		return ssh.Destination{}, nil, err
	}
	dest, err := spot.PrepareInstanceSSH(context.Background(), awsCfg, spotsh.InstanceID(selectedInstance.InstanceId))
	return dest, args, err
}

func (c *cli) parseInstanceArgs(cmdName string, args []string) (string, []string, error) {
	f := c.flagSet(cmdName)
	id := f.String("instance-id", "", "EC2 instance id")
	if err := f.Parse(args); err != nil {
		return "", nil, err
	}
	return *id, f.Args(), nil
}

func selectOrLaunch(awsCfg aws.Config, canLaunch bool, instanceId string) (*spot.LaunchEc2SpotResult, error) {
	selectedInstance, err := selectShell(awsCfg, canLaunch, instanceId)
	if err != nil {
		return nil, err
	}
	if selectedInstance.LocalKeyFile == "" {
		return nil, fmt.Errorf("Could not find local ssh key for instance w/ id %v", selectedInstance.InstanceId)
	}
	return selectedInstance, nil
}

func selectShell(awsCfg aws.Config, canLaunch bool,
	instanceId string) (*spot.LaunchEc2SpotResult, error) {

	launchResults, err := spot.LookupEc2Spot(context.Background(), awsCfg,
		ec2.DefaultTagPrefix)
	if err == nil && len(launchResults) == 0 {
		if canLaunch {
			launchArgs, err := newLaunchArgsFromSettings(provider.RegionID(awsCfg.Region))
			if err != nil {
				return nil, err
			}
			var newLaunchResult spot.LaunchEc2SpotResult

			fmt.Fprintf(os.Stderr, "Launching new spot instance in %v...\n",
				awsCfg.Region)

			ctx := context.Background()
			newLaunchResult, err = spot.LaunchEc2Spot(ctx, awsCfg, launchArgs)
			launchResults = append(launchResults, newLaunchResult)
		} else {
			err = errNoRunningInstances
		}
	}
	if err != nil {
		return nil, fmt.Errorf("Failed to lookup/launch instance: %w", err)
	}

	if len(launchResults) > 1 && instanceId == "" {
		errStr := "Multiple spotsh instances found; please disambiguate w/ --instance-id:"
		for _, lr := range launchResults {
			errStr = fmt.Sprintf("%v\n\t%v:%v", errStr, lr.InstanceId,
				lr.PublicIp)
		}
		return nil, fmt.Errorf("%v", errStr)
	}

	var selectedInstance *spot.LaunchEc2SpotResult
	for idx, lr := range launchResults {
		if instanceId == "" || instanceId == lr.InstanceId {
			selectedInstance = &launchResults[idx]
			break
		}
	}

	if selectedInstance == nil {
		return nil, fmt.Errorf("Could not find spotsh instance w/ id %v",
			instanceId)
	}
	return selectedInstance, nil
}

func (c *cli) sshCommon(canLaunch bool, args []string) error {
	dest, args, err := c.prepareDestination("spotsh ssh", canLaunch, args)
	if err != nil {
		return err
	}
	if err := ssh.Exec(dest, args, os.Stderr); err != nil {
		return fmt.Errorf("failed to exec ssh: %w", err)
	}
	return nil
}

func newLaunchArgsFromSettings(region provider.RegionID) (*spot.LaunchEc2SpotArgs, error) {
	args, err := spot.LocalLaunchDefaults(region)
	if err != nil {
		return nil, err
	}
	file, err := config.GlobalFile()
	if err != nil {
		return nil, err
	}
	settings, err := file.Load()
	if err != nil {
		return nil, err
	}
	args.Os = settings.OperatingSystem()
	return &args, nil
}

func (c *cli) priceMain(args []string) error {
	var allAzs, sortVCPU bool
	var iTypes []types.InstanceType
	f := c.flagSet("spotsh price")
	f.Func("types", "Comma-separated instance types (uses saved types when omitted)", func(value string) error {
		iTypes = string2iTypeSlice(value)
		return nil
	})
	f.BoolVar(&allAzs, "all-azs", false, "Display spot prices for all availability zones")
	f.BoolVar(&sortVCPU, "sort-vcpu", false, "Sort by per-vCPU spot price")
	if err := f.Parse(args); err != nil {
		return err
	}

	awsCfg, err := c.legacyAWSConfig(true, true)
	if err != nil {
		return err
	}
	if iTypes == nil {
		defaults, err := spot.LocalLaunchDefaults(provider.RegionID(awsCfg.Region))
		if err != nil {
			return err
		}
		iTypes = defaults.InstanceTypes
	}
	lookupResult, err := spot.LookupEc2SpotPrices(awsCfg, iTypes)
	if err != nil {
		return err
	}

	spotPriceLines := make([]spotPriceLine, 0)
	for _, lookupInst := range lookupResult.InstanceTypes {
		for _, lookupReg := range lookupInst.Regions {
			if lookupReg.CheapestAz == nil {
				continue
			}

			if allAzs {
				for _, lookupAz := range lookupReg.Azs {
					spotPriceLines = append(spotPriceLines,
						newSpotPriceLine(lookupInst, lookupAz))
				}
			} else {
				spotPriceLines = append(spotPriceLines,
					newSpotPriceLine(lookupInst, lookupReg.CheapestAz))
			}
		}
	}
	sortSpotPriceLines(spotPriceLines, sortVCPU)
	printSpotPriceLines(spotPriceLines)

	return nil
}

type spotPriceLine struct {
	spotPrice      float64
	spotPriceVCPU  float64
	instanceType   string
	azName         string
	price          string
	priceVCPU      string
	placementScore string
}

type spotPriceColumnWidths struct {
	instanceType   int
	azName         int
	price          spotPriceDecimalColumnWidth
	priceVCPU      spotPriceDecimalColumnWidth
	placementScore int
}

var spotPriceHeader = spotPriceLine{
	instanceType:   "INSTANCE_TYPE",
	azName:         "AZ",
	price:          "SPOT_PRICE",
	priceVCPU:      "VCPU_PRICE",
	placementScore: "SCORE",
}

func newSpotPriceLine(lookupInst *spot.LookupEc2SpotPriceIType,
	lookupAz *spot.LookupEc2SpotPriceAz) spotPriceLine {

	placementScore := "-"
	if lookupAz.PlacementScore != 0 {
		placementScore = fmt.Sprintf("%v/10", lookupAz.PlacementScore)
	}

	return spotPriceLine{
		spotPrice:      lookupAz.CurPrice,
		spotPriceVCPU:  lookupAz.CurPriceVCPU,
		instanceType:   string(lookupInst.InstanceType),
		azName:         lookupAz.AzName,
		price:          fmt.Sprintf("$%v/hr", lookupAz.CurPrice),
		priceVCPU:      fmt.Sprintf("%.4v¢/vcpu_hr", lookupAz.CurPriceVCPU*100),
		placementScore: placementScore,
	}
}

func sortSpotPriceLines(lines []spotPriceLine, sortVCPU bool) {
	sort.Slice(lines, func(i, j int) bool {
		if sortVCPU && lines[i].spotPriceVCPU != lines[j].spotPriceVCPU {
			return lines[i].spotPriceVCPU < lines[j].spotPriceVCPU
		}
		if lines[i].spotPrice != lines[j].spotPrice {
			return lines[i].spotPrice < lines[j].spotPrice
		}
		if lines[i].instanceType != lines[j].instanceType {
			return lines[i].instanceType < lines[j].instanceType
		}

		return lines[i].azName < lines[j].azName
	})
}

func printSpotPriceLines(lines []spotPriceLine) {
	if len(lines) == 0 {
		return
	}

	widths := spotPriceColumnWidthsFromLines(lines)
	printSpotPriceLine(spotPriceHeader, widths)
	for _, line := range lines {
		printSpotPriceLine(line, widths)
	}
}

func spotPriceColumnWidthsFromLines(lines []spotPriceLine) spotPriceColumnWidths {
	widths := spotPriceColumnWidths{}
	widths.grow(spotPriceHeader)
	for _, line := range lines {
		widths.grow(line)
	}

	return widths
}

func (widths *spotPriceColumnWidths) grow(line spotPriceLine) {
	widths.instanceType = maxStringWidth(widths.instanceType, line.instanceType)
	widths.azName = maxStringWidth(widths.azName, line.azName)
	widths.price.grow(line.price)
	widths.priceVCPU.grow(line.priceVCPU)
	widths.placementScore = maxStringWidth(widths.placementScore,
		line.placementScore)
}

func maxStringWidth(curMax int, str string) int {
	strWidth := utf8.RuneCountInString(str)
	if strWidth > curMax {
		return strWidth
	}

	return curMax
}

type spotPriceDecimalColumnWidth struct {
	minWidth int
	left     int
	right    int
}

func (width *spotPriceDecimalColumnWidth) grow(str string) {
	width.minWidth = maxStringWidth(width.minWidth, str)

	left, right, ok := strings.Cut(str, ".")
	if !ok {
		return
	}
	width.left = maxStringWidth(width.left, left)
	width.right = maxStringWidth(width.right, right)
}

func (width spotPriceDecimalColumnWidth) valueWidth() int {
	if width.left == 0 && width.right == 0 {
		return width.minWidth
	}

	decimalWidth := width.left + 1 + width.right
	if width.minWidth > decimalWidth {
		return width.minWidth
	}

	return decimalWidth
}

func (width spotPriceDecimalColumnWidth) format(str string) string {
	columnWidth := width.valueWidth()
	left, right, ok := strings.Cut(str, ".")
	if !ok {
		return fmt.Sprintf("%*s", columnWidth, str)
	}

	decimalWidth := width.left + 1 + width.right
	extraLeftPadding := columnWidth - decimalWidth
	return fmt.Sprintf("%*s.%-*s",
		extraLeftPadding+width.left, left,
		width.right, right)
}

func printSpotPriceLine(line spotPriceLine, widths spotPriceColumnWidths) {
	fmt.Printf("%-*s  %-*s  %s  %s  %*s\n",
		widths.instanceType, line.instanceType,
		widths.azName, line.azName,
		widths.price.format(line.price),
		widths.priceVCPU.format(line.priceVCPU),
		widths.placementScore, line.placementScore)
}
