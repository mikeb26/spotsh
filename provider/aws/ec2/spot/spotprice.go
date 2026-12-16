/* Copyright © 2022-2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/mikeb26/spotsh/provider"
	spotaws "github.com/mikeb26/spotsh/provider/aws"
)

type LookupEc2SpotPriceAz struct {
	AzName         string
	CurPrice       float64
	CurPriceVCPU   float64
	PlacementScore int32
}

type LookupEc2SpotPriceRegion struct {
	Region     string
	Azs        map[string]*LookupEc2SpotPriceAz
	CheapestAz *LookupEc2SpotPriceAz
}

type LookupEc2SpotPriceIType struct {
	InstanceType   types.InstanceType
	Regions        map[string]*LookupEc2SpotPriceRegion
	CheapestRegion *LookupEc2SpotPriceRegion
}

type LookupEc2SpotPriceResult struct {
	InstanceTypes map[types.InstanceType]*LookupEc2SpotPriceIType
	CheapestIType *LookupEc2SpotPriceIType
}

func LookupEc2SpotPrices(awsCfg aws.Config,
	iTypes []types.InstanceType) (*LookupEc2SpotPriceResult, error) {

	return lookupEc2SpotPrices(context.Background(), awsCfg, iTypes)
}

// RegionalPrices returns current Linux/UNIX Spot prices in one concrete region.
// An empty type list uses the saved Spot types or the built-in defaults.
// Types with no price data have an empty AZ map and no cheapest AZ.
// A placement score of zero means no score was available.
func (p *Provider) RegionalPrices(ctx context.Context, region provider.RegionID,
	iTypes []types.InstanceType) (*LookupEc2SpotPriceResult, error) {

	cfg, err := regionalConfig(ctx, region)
	if err != nil {
		return nil, err
	}
	if len(iTypes) == 0 {
		saved, err := p.loadSettings()
		if err != nil {
			return nil, err
		}
		iTypes = saved.launchDefaults(region).InstanceTypes
	}
	return lookupSpotPrices(ctx, cfg, iTypes)
}

func lookupEc2SpotPrices(ctx context.Context, awsCfg aws.Config,
	iTypes []types.InstanceType) (*LookupEc2SpotPriceResult, error) {

	if len(iTypes) == 0 {
		return nil, errNoPriceTypes
	}
	var result *LookupEc2SpotPriceResult
	var err error
	if awsCfg.Region == "all" {
		result, err = lookupSpotPricesAllRegions(ctx, awsCfg, iTypes)
	} else {
		result, err = lookupSpotPrices(ctx, awsCfg, iTypes)
	}
	if err != nil {
		return nil, err
	}
	if result.CheapestIType == nil {
		return nil, fmt.Errorf("None of %v appear to be available in region %v",
			iTypes, awsCfg.Region)
	}
	return result, nil
}

func lookupSpotPricesAllRegions(ctx context.Context, cfg aws.Config,
	iTypes []types.InstanceType) (*LookupEc2SpotPriceResult, error) {

	result := newSpotPriceResult(iTypes)
	query := func(work context.Context, regionalCfg aws.Config) (*LookupEc2SpotPriceResult, error) {
		return lookupSpotPrices(work, regionalCfg, iTypes)
	}
	regions, err := spotaws.QueryRegionalConfigs(ctx, cfg, query)
	if err != nil {
		return nil, err
	}
	for regional, err := range regions {
		if err != nil {
			return nil, err
		}
		region := string(regional.Region)
		for _, iType := range iTypes {
			price := regional.Value.InstanceTypes[iType].Regions[region]
			result.InstanceTypes[iType].Regions[region] = price
			updateCheapestPrice(result, iType, price)
		}
	}
	return result, nil
}

func newSpotPriceResult(iTypes []types.InstanceType) *LookupEc2SpotPriceResult {
	result := &LookupEc2SpotPriceResult{InstanceTypes: make(map[types.InstanceType]*LookupEc2SpotPriceIType, len(iTypes))}
	for _, iType := range iTypes {
		result.InstanceTypes[iType] = &LookupEc2SpotPriceIType{
			InstanceType: iType,
			Regions:      make(map[string]*LookupEc2SpotPriceRegion),
		}
	}
	return result
}

func lookupSpotPrices(ctx context.Context, awsCfg aws.Config,
	iTypes []types.InstanceType) (*LookupEc2SpotPriceResult, error) {

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(iTypes) == 0 {
		return nil, errNoPriceTypes
	}

	curReg := awsCfg.Region
	result := newSpotPriceResult(iTypes)
	for _, entry := range result.InstanceTypes {
		entry.Regions[curReg] = &LookupEc2SpotPriceRegion{
			Region: curReg,
			Azs:    make(map[string]*LookupEc2SpotPriceAz),
		}
	}

	ec2Client := ec2.NewFromConfig(awsCfg)
	dryRun := false
	startTime := time.Date(2199, time.January, 1, 0, 0, 0, 0, time.UTC)
	pricePages := ec2.NewDescribeSpotPriceHistoryPaginator(ec2Client, &ec2.DescribeSpotPriceHistoryInput{
		DryRun:              &dryRun,
		InstanceTypes:       iTypes,
		ProductDescriptions: []string{"Linux/UNIX"},
		StartTime:           &startTime,
	})
	var prices []types.SpotPrice
	iTypesWithSpotPrices := make([]types.InstanceType, 0)
	iTypesWithSpotPricesSeen := make(map[types.InstanceType]bool)
	priceTokens := make(map[string]bool)
	for pricePages.HasMorePages() {
		page, err := pricePages.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		if token := aws.ToString(page.NextToken); token != "" {
			if priceTokens[token] {
				return nil, fmt.Errorf("describe Spot price history: %w", errRepeatedPaginationToken)
			}
			priceTokens[token] = true
		}
		for _, entry := range page.SpotPriceHistory {
			if result.InstanceTypes[entry.InstanceType] == nil ||
				aws.ToString(entry.AvailabilityZone) == "" || aws.ToString(entry.SpotPrice) == "" {
				continue
			}
			prices = append(prices, entry)
			if !iTypesWithSpotPricesSeen[entry.InstanceType] {
				iTypesWithSpotPricesSeen[entry.InstanceType] = true
				iTypesWithSpotPrices = append(iTypesWithSpotPrices, entry.InstanceType)
			}
		}
	}
	placementScores, err := lookupEc2SpotPlacementScores(ctx, ec2Client, curReg,
		iTypesWithSpotPrices)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err != nil {
		// Spot placement scores are best-effort. Some regions do not support
		// GetSpotPlacementScores, and callers should still get spot price output
		// with an unknown placement score rather than a hard failure.
		placementScores = make(map[string]int32)
	}

	for _, entry := range prices {
		iType := entry.InstanceType
		azName := *entry.AvailabilityZone
		azId := aws.ToString(entry.AvailabilityZoneId)
		curPrice, err := strconv.ParseFloat(*entry.SpotPrice, 64)
		if err != nil {
			return nil, fmt.Errorf("Failed to parse float %v for %v:%v:%v: %w",
				entry.SpotPrice, iType, curReg, azName, err)
		}
		lookupAz := &LookupEc2SpotPriceAz{
			AzName:         azName,
			CurPrice:       curPrice,
			CurPriceVCPU:   curPrice / float64(getVCPUCount(iType)),
			PlacementScore: placementScores[azId],
		}

		region := result.InstanceTypes[iType].Regions[curReg]
		region.Azs[azName] = lookupAz
		if region.CheapestAz == nil || curPrice < region.CheapestAz.CurPrice {
			region.CheapestAz = lookupAz
		}
		updateCheapestPrice(result, iType, region)
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func lookupEc2SpotPlacementScores(ctx context.Context, ec2Client *ec2.Client,
	curReg string, iTypes []types.InstanceType) (map[string]int32, error) {

	placementScores := make(map[string]int32)
	instanceTypes := make([]string, 0, len(iTypes))
	for _, iType := range iTypes {
		instanceTypes = append(instanceTypes, string(iType))
	}
	if len(instanceTypes) == 0 {
		return placementScores, nil
	}

	scorePages := ec2.NewGetSpotPlacementScoresPaginator(ec2Client, &ec2.GetSpotPlacementScoresInput{
		InstanceTypes:          instanceTypes,
		RegionNames:            []string{curReg},
		SingleAvailabilityZone: aws.Bool(true),
		TargetCapacity:         aws.Int32(1),
		TargetCapacityUnitType: types.TargetCapacityUnitTypeUnits,
	})
	scoreTokens := make(map[string]bool)
	for scorePages.HasMorePages() {
		page, err := scorePages.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("Failed to get spot placement scores for %v in %v: %w",
				iTypes, curReg, err)
		}
		if token := aws.ToString(page.NextToken); token != "" {
			if scoreTokens[token] {
				return nil, fmt.Errorf("get Spot placement scores: %w", errRepeatedPaginationToken)
			}
			scoreTokens[token] = true
		}
		for _, score := range page.SpotPlacementScores {
			azId := aws.ToString(score.AvailabilityZoneId)
			if azId != "" && score.Score != nil {
				placementScores[azId] = *score.Score
			}
		}
	}

	return placementScores, nil
}

func updateCheapestPrice(result *LookupEc2SpotPriceResult, iType types.InstanceType,
	region *LookupEc2SpotPriceRegion) {

	if region.CheapestAz == nil {
		return
	}
	price := region.CheapestAz.CurPrice
	lookupIType := result.InstanceTypes[iType]
	if lookupIType.CheapestRegion == nil || price < lookupIType.CheapestRegion.CheapestAz.CurPrice {
		lookupIType.CheapestRegion = region
	}
	if result.CheapestIType == nil || price < result.CheapestIType.CheapestRegion.CheapestAz.CurPrice {
		result.CheapestIType = lookupIType
	}
}
