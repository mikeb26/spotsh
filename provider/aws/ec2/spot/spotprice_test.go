/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/mikeb26/spotsh/internal/config"
	"github.com/mikeb26/spotsh/provider"
)

func TestSpotRegionalPricesOffline(t *testing.T) {
	const region provider.RegionID = "me-south-1"
	iTypes := []types.InstanceType{"c6a.large", "c6a.xlarge", "c6a.2xlarge"}
	spotTestAWS(t, spotTestEast, func(w http.ResponseWriter, r *http.Request) {
		if got := spotTestSigningRegion(r); got != region {
			t.Errorf("pricing request signed for %q, want %q", got, region)
		}
		switch action := r.Form.Get("Action"); action {
		case "DescribeSpotPriceHistory":
			if r.Form.Get("NextToken") == "" {
				fmt.Fprint(w, `<DescribeSpotPriceHistoryResponse><spotPriceHistorySet>
					<item><instanceType>c6a.large</instanceType><availabilityZone>me-south-1a</availabilityZone><availabilityZoneId>mes1-az1</availabilityZoneId><spotPrice>0.06</spotPrice></item>
				</spotPriceHistorySet><nextToken>more-prices</nextToken></DescribeSpotPriceHistoryResponse>`)
				return
			}
			if got := r.Form.Get("NextToken"); got != "more-prices" {
				t.Errorf("price history token = %q, want more-prices", got)
			}
			fmt.Fprint(w, `<DescribeSpotPriceHistoryResponse><spotPriceHistorySet>
				<item><instanceType>c6a.large</instanceType><availabilityZone>me-south-1b</availabilityZone><availabilityZoneId>mes1-az2</availabilityZoneId><spotPrice>0.04</spotPrice></item>
				<item><instanceType>c6a.xlarge</instanceType><availabilityZone>me-south-1a</availabilityZone><availabilityZoneId>mes1-az1</availabilityZoneId><spotPrice>0.05</spotPrice></item>
			</spotPriceHistorySet></DescribeSpotPriceHistoryResponse>`)
		case "GetSpotPlacementScores":
			if got := r.Form.Get("RegionName.1"); got != string(region) {
				t.Errorf("placement score region = %q, want %q", got, region)
			}
			if r.Form.Get("InstanceType.3") != "" {
				t.Error("placement score requested for a type without price data")
			}
			if r.Form.Get("NextToken") == "" {
				fmt.Fprint(w, `<GetSpotPlacementScoresResponse><nextToken>more-scores</nextToken></GetSpotPlacementScoresResponse>`)
				return
			}
			if got := r.Form.Get("NextToken"); got != "more-scores" {
				t.Errorf("placement score token = %q, want more-scores", got)
			}
			fmt.Fprint(w, `<GetSpotPlacementScoresResponse><spotPlacementScoreSet>
				<item><availabilityZoneId>mes1-az2</availabilityZoneId><score>8</score></item>
			</spotPlacementScoreSet></GetSpotPlacementScoresResponse>`)
		default:
			t.Errorf("unexpected EC2 action %q", action)
			w.WriteHeader(http.StatusBadRequest)
		}
	})

	ctx := t.Context()
	p := New()
	result, err := p.RegionalPrices(ctx, region, iTypes)
	if err != nil {
		t.Fatal(err)
	}
	r := result[iTypes[0]]
	if len(r.Azs) != 2 || r.CheapestAz != r.Azs["me-south-1b"] {
		t.Fatalf("unexpected price choices for %s: %+v", region, r)
	}
	if got, want := *r.CheapestAz, (LookupEc2SpotPriceAz{
		AzName: "me-south-1b", CurPrice: 0.04, CurPriceVCPU: 0.02, PlacementScore: 8,
	}); got != want {
		t.Errorf("cheapest AZ = %+v, want %+v", got, want)
	}
	if got := r.Azs["me-south-1a"].PlacementScore; got != 0 {
		t.Errorf("missing placement score = %d, want 0", got)
	}
	xlarge := result[iTypes[1]].CheapestAz
	if xlarge.CurPriceVCPU != 0.0125 {
		t.Errorf("per-vCPU price = %v, want 0.0125", xlarge.CurPriceVCPU)
	}
	missing := result[iTypes[2]]
	if len(missing.Azs) != 0 || missing.CheapestAz != nil {
		t.Errorf("type without price data = %+v", missing)
	}

	cfg, err := regionalConfig(ctx, region)
	if err != nil {
		t.Fatal(err)
	}
	overrides, err := getFleetLaunchTemplateOverrides(ctx, cfg, &LaunchArgs{InstanceTypes: iTypes})
	if err != nil {
		t.Fatal(err)
	}
	if len(overrides) != 3 || overrides[0].InstanceType != iTypes[0] ||
		aws.ToString(overrides[0].AvailabilityZone) != r.CheapestAz.AzName ||
		overrides[1].InstanceType != iTypes[1] || aws.ToString(overrides[1].AvailabilityZone) != xlarge.AzName ||
		overrides[2].InstanceType != iTypes[0] || aws.ToString(overrides[2].AvailabilityZone) != "me-south-1a" {
		t.Errorf("Fleet candidates differ from reported prices: %+v", overrides)
	}

	args := &LaunchArgs{InstanceTypes: iTypes, AzNames: []string{"me-south-1c"}}
	if _, err := getFleetLaunchTemplateOverrides(ctx, cfg, args); err == nil || !strings.Contains(err.Error(), "me-south-1c") {
		t.Errorf("Fleet candidate error = %v, want the zone without quotes", err)
	}
}

func TestSpotRegionalPriceDefaultsOffline(t *testing.T) {
	spotTestAWS(t, spotTestEast, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Form.Get("Action"); got != "DescribeSpotPriceHistory" {
			t.Errorf("EC2 action = %q, want DescribeSpotPriceHistory", got)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, `<DescribeSpotPriceHistoryResponse/>`)
	})
	ctx := t.Context()
	p := New()
	checkTypes := func(given, want []types.InstanceType) {
		t.Helper()
		result, err := p.RegionalPrices(ctx, spotTestEast, given)
		if err != nil {
			t.Fatal(err)
		}
		if len(result) != len(want) {
			t.Fatalf("empty regional pricing result = %+v, want types %v", result, want)
		}
		for _, iType := range want {
			if entry := result[iType]; entry == nil || entry.CheapestAz != nil {
				t.Errorf("type without price data %q = %+v", iType, entry)
			}
		}
	}
	checkTypes(nil, DefaultInstanceTypes)
	legacyPath, err := config.LegacyPath()
	if err != nil {
		t.Fatal(err)
	}
	legacy := config.File[settings]{Path: legacyPath}
	legacyTypes := []types.InstanceType{"c6a.large", "c7a.large"}
	if err := legacy.Save(settings{InstanceTypes: legacyTypes}); err != nil {
		t.Fatal(err)
	}
	checkTypes(nil, legacyTypes)

	file, err := p.settingsFile()
	if err != nil {
		t.Fatal(err)
	}
	savedTypes := []types.InstanceType{"c8a.large"}
	if err := file.Save(settings{InstanceTypes: savedTypes}); err != nil {
		t.Fatal(err)
	}
	checkTypes(nil, savedTypes)
	explicitTypes := []types.InstanceType{"c6i.large"}
	checkTypes(explicitTypes, explicitTypes)
	checkTypes(nil, savedTypes)

	cfg, err := regionalConfig(ctx, spotTestEast)
	if err != nil {
		t.Fatal(err)
	}
	if result, err := lookupLaunchPrices(ctx, cfg, explicitTypes); result != nil || err == nil ||
		!strings.Contains(err.Error(), "appear to be available") {
		t.Errorf("launch pricing with no data = %v, %v", result, err)
	}
	if _, err := lookupLaunchPrices(ctx, cfg, nil); !errors.Is(err, errNoPriceTypes) {
		t.Errorf("launch pricing with no requested types = %v, want %v", err, errNoPriceTypes)
	}
	if _, err := p.RegionalPrices(ctx, "all", nil); err == nil || !strings.Contains(err.Error(), "single EC2 region") {
		t.Errorf("aggregate region passed to RegionalPrices = %v", err)
	}
}

func TestSpotRegionalPriceCancellationOffline(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	spotTestAWS(t, spotTestEast, func(w http.ResponseWriter, r *http.Request) {
		switch action := r.Form.Get("Action"); action {
		case "DescribeSpotPriceHistory":
			fmt.Fprint(w, `<DescribeSpotPriceHistoryResponse><spotPriceHistorySet>
				<item><instanceType>c6a.large</instanceType><availabilityZone>us-east-1a</availabilityZone><spotPrice>0.04</spotPrice></item>
			</spotPriceHistorySet></DescribeSpotPriceHistoryResponse>`)
		case "GetSpotPlacementScores":
			if r.Form.Get("NextToken") == "" {
				fmt.Fprint(w, `<GetSpotPlacementScoresResponse><nextToken>scores-next</nextToken></GetSpotPlacementScoresResponse>`)
				return
			}
			cancel()
			<-r.Context().Done()
		default:
			t.Errorf("unexpected EC2 action %q", action)
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	iTypes := []types.InstanceType{"c6a.large"}
	if result, err := New().RegionalPrices(ctx, spotTestEast, iTypes); result != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("canceled RegionalPrices = %v, %v, want context.Canceled", result, err)
	}
}

func TestSpotRegionalPriceIncompleteOffline(t *testing.T) {
	spotTestAWS(t, spotTestEast, func(w http.ResponseWriter, r *http.Request) {
		switch action := r.Form.Get("Action"); action {
		case "DescribeSpotPriceHistory":
			fmt.Fprint(w, `<DescribeSpotPriceHistoryResponse><spotPriceHistorySet>
				<item><instanceType>c6a.large</instanceType><availabilityZone>us-east-1a</availabilityZone><availabilityZoneId>use1-az1</availabilityZoneId><spotPrice>0.04</spotPrice></item>
				<item><instanceType>c6a.large</instanceType><availabilityZone>us-east-1b</availabilityZone></item>
				<item><instanceType>c6a.xlarge</instanceType><spotPrice>0.02</spotPrice></item>
			</spotPriceHistorySet></DescribeSpotPriceHistoryResponse>`)
		case "GetSpotPlacementScores":
			if r.Form.Get("InstanceType.2") != "" {
				t.Error("placement score requested for a type without complete price data")
			}
			if r.Form.Get("NextToken") == "" {
				fmt.Fprint(w, `<GetSpotPlacementScoresResponse><spotPlacementScoreSet><item>
					<availabilityZoneId>use1-az1</availabilityZoneId><score>4</score>
					</item></spotPlacementScoreSet><nextToken>scores-next</nextToken></GetSpotPlacementScoresResponse>`)
				return
			}
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `<Response><Errors><Error><Code>UnauthorizedOperation</Code></Error></Errors></Response>`)
		default:
			t.Errorf("unexpected EC2 action %q", action)
			w.WriteHeader(http.StatusBadRequest)
		}
	})

	iTypes := []types.InstanceType{"c6a.large", "c6a.xlarge"}
	result, err := New().RegionalPrices(t.Context(), spotTestEast, iTypes)
	if err != nil {
		t.Fatal(err)
	}
	large := result[iTypes[0]]
	xlarge := result[iTypes[1]]
	if len(large.Azs) != 1 || large.CheapestAz == nil || large.CheapestAz.AzName != "us-east-1a" ||
		large.CheapestAz.PlacementScore != 0 || len(xlarge.Azs) != 0 || xlarge.CheapestAz != nil {
		t.Errorf("pricing with incomplete data = %+v, %+v", large, xlarge)
	}
}

func TestSpotRegionalPriceHistoryPageFailureOffline(t *testing.T) {
	spotTestAWS(t, spotTestEast, func(w http.ResponseWriter, r *http.Request) {
		if action := r.Form.Get("Action"); action != "DescribeSpotPriceHistory" {
			t.Errorf("unexpected EC2 action %q", action)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Form.Get("NextToken") == "" {
			fmt.Fprint(w, `<DescribeSpotPriceHistoryResponse><spotPriceHistorySet><item>
				<instanceType>c6a.large</instanceType><availabilityZone>us-east-1a</availabilityZone><spotPrice>0.04</spotPrice>
				</item></spotPriceHistorySet><nextToken>prices-next</nextToken></DescribeSpotPriceHistoryResponse>`)
			return
		}
		writeInventoryDenied(w)
	})
	result, err := New().RegionalPrices(t.Context(), spotTestEast, []types.InstanceType{"c6a.large"})
	if result != nil || err == nil || !strings.Contains(err.Error(), "UnauthorizedOperation") {
		t.Fatalf("pricing with a failed history page = %v, %v", result, err)
	}
}
