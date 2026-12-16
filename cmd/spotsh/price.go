/* Copyright © 2022-2024,2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/mikeb26/spotsh/provider"
	"github.com/mikeb26/spotsh/provider/aws/ec2/spot"
)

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

	awsCfg, err := c.legacyAWSConfig()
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
