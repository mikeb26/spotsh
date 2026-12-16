/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import (
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/mikeb26/spotsh/provider"
)

// Prices combines regional Spot quotes into one sorted table or CSV report.
func (p *Provider) Prices(ctx context.Context, regions []provider.RegionID, opts provider.PriceOptions, args provider.PriceArgs) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var query PriceArgs
	if args != nil {
		spotArgs, ok := args.(*PriceArgs)
		if !ok {
			return "", fmt.Errorf("%w, got %T", errPriceArgsType, args)
		}
		if spotArgs != nil {
			query = *spotArgs
		}
	}
	if len(regions) == 0 {
		return "", errNoPriceRegions
	}

	var lines []spotPriceLine
	loadPrices := func(work context.Context, region provider.RegionID) (*LookupEc2SpotPriceResult, error) {
		return p.RegionalPrices(work, region, query.InstanceTypes)
	}
	for prices, err := range provider.QueryRegions(ctx, regions, loadPrices) {
		if err != nil {
			return "", fmt.Errorf("EC2 Spot prices: %w", err)
		}
		for _, inst := range prices.Value.InstanceTypes {
			regional := inst.Regions[string(prices.Region)]
			if query.AllAZs {
				for _, az := range regional.Azs {
					lines = append(lines, newSpotPriceLine(inst, az))
				}
			} else if regional.CheapestAz != nil {
				lines = append(lines, newSpotPriceLine(inst, regional.CheapestAz))
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if len(lines) == 0 {
		return "", fmt.Errorf("%w in regions %v", errNoPriceQuotes, regions)
	}

	sortSpotPriceLines(lines, query.SortVCPU)
	var out strings.Builder
	if opts.CSV {
		if err := writeSpotPriceCSV(&out, lines); err != nil {
			return "", err
		}
	} else {
		printSpotPriceLines(&out, lines)
	}
	return out.String(), nil
}

type spotPriceLine struct {
	spotPrice      float64
	spotPriceVCPU  float64
	score          int32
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

func newSpotPriceLine(lookupInst *LookupEc2SpotPriceIType,
	lookupAz *LookupEc2SpotPriceAz) spotPriceLine {

	placementScore := "-"
	if lookupAz.PlacementScore != 0 {
		placementScore = fmt.Sprintf("%v/10", lookupAz.PlacementScore)
	}

	return spotPriceLine{
		spotPrice:      lookupAz.CurPrice,
		spotPriceVCPU:  lookupAz.CurPriceVCPU,
		score:          lookupAz.PlacementScore,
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

func writeSpotPriceCSV(out io.Writer, lines []spotPriceLine) error {
	w := csv.NewWriter(out)
	if err := w.Write([]string{spotPriceHeader.instanceType, spotPriceHeader.azName, spotPriceHeader.price,
		spotPriceHeader.priceVCPU, spotPriceHeader.placementScore}); err != nil {
		return err
	}
	for _, line := range lines {
		score := ""
		if line.score != 0 {
			score = strconv.FormatInt(int64(line.score), 10)
		}
		if err := w.Write([]string{
			line.instanceType, line.azName,
			strconv.FormatFloat(line.spotPrice, 'g', -1, 64),
			strconv.FormatFloat(line.spotPriceVCPU*100, 'g', 15, 64), score,
		}); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}

func printSpotPriceLines(out io.Writer, lines []spotPriceLine) {
	widths := spotPriceColumnWidths{}
	widths.grow(spotPriceHeader)
	for _, line := range lines {
		widths.grow(line)
	}

	printSpotPriceLine(out, spotPriceHeader, widths)
	for _, line := range lines {
		printSpotPriceLine(out, line, widths)
	}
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
	return max(curMax, utf8.RuneCountInString(str))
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
	return max(width.minWidth, width.left+1+width.right)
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

func printSpotPriceLine(out io.Writer, line spotPriceLine, widths spotPriceColumnWidths) {
	fmt.Fprintf(out, "%-*s  %-*s  %s  %s  %*s\n",
		widths.instanceType, line.instanceType,
		widths.azName, line.azName,
		widths.price.format(line.price),
		widths.priceVCPU.format(line.priceVCPU),
		widths.placementScore, line.placementScore)
}
