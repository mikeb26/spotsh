/* Copyright © 2022-2026 Mike Brown. All Rights Reserved.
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

	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider"
	"github.com/mikeb26/spotsh/provider/aws/internal/awstest"
)

func TestFleetPriceCancellationOffline(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	spotTestAWS(t, spotTestEast, func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Authorization"), "/us-west-2/ec2/") {
			t.Error("expected pricing request signed for the launch region")
		}
		switch action := r.Form.Get("Action"); action {
		case "DescribeSpotPriceHistory":
			fmt.Fprint(w, `<DescribeSpotPriceHistoryResponse><spotPriceHistorySet><item><instanceType>c6a.large</instanceType><availabilityZone>us-west-2a</availabilityZone><spotPrice>0.02</spotPrice></item></spotPriceHistorySet></DescribeSpotPriceHistoryResponse>`)
		case "GetSpotPlacementScores":
			cancel()
			<-r.Context().Done()
		default:
			t.Errorf("unexpected EC2 action %q", action)
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	cfg, err := regionalConfig(ctx, spotTestWest)
	if err != nil {
		t.Fatal(err)
	}
	args := &LaunchEc2SpotArgs{InstanceTypes: []types.InstanceType{"c6a.large"}}
	if overrides, err := getFleetLaunchTemplateOverrides(ctx, cfg, args, "sg-test"); overrides != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("launch price lookup = %v, %v, want context.Canceled", overrides, err)
	}
}

func TestLaunch(t *testing.T) {
	cfg := awstest.LoadConfigOrSkip(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	inst, err := New().Launch(t.Context(), provider.RegionID(cfg.Region), spotsh.InstanceLaunchOptions{}, nil)
	if err != nil {
		t.Fatalf("failed to launch spot instance: %v", err)
	}
	defer func() {
		if err := inst.Terminate(context.Background()); err != nil {
			t.Errorf("failed to terminate test instance: %v", err)
		}
	}()

	if !strings.HasPrefix(string(inst.ID()), "i-") || !strings.HasPrefix(string(inst.SourceImageID()), "ami-") {
		t.Errorf("unexpected instance ID %q or source image ID %q", inst.ID(), inst.SourceImageID())
	}
}

func TestBuildFleetLaunchTemplateOverridesFiltersAllowedAzs(t *testing.T) {
	iType := types.InstanceType("c8i.48xlarge")
	spotPriceResult := newTestSpotPriceResult(iType,
		map[string]float64{
			"ap-southeast-5b": 0.70,
			"ap-southeast-5c": 0.88,
		})

	overrides := buildFleetLaunchTemplateOverrides([]types.InstanceType{iType}, []string{"ap-southeast-5c"}, spotPriceResult)

	if len(overrides) != 1 {
		t.Fatalf("expected 1 override, got %v", len(overrides))
	}
	if overrides[0].InstanceType != iType {
		t.Fatalf("unexpected instance type: %v", overrides[0].InstanceType)
	}
	if overrides[0].AvailabilityZone == nil || *overrides[0].AvailabilityZone != "ap-southeast-5c" {
		t.Fatalf("unexpected availability zone: %v", overrides[0].AvailabilityZone)
	}
}

func TestBuildFleetLaunchTemplateOverridesSortsBySpotPrice(t *testing.T) {
	iType := types.InstanceType("c8i.48xlarge")
	spotPriceResult := newTestSpotPriceResult(iType,
		map[string]float64{
			"ap-southeast-5a": 0.90,
			"ap-southeast-5c": 0.88,
		})

	overrides := buildFleetLaunchTemplateOverrides([]types.InstanceType{iType}, nil, spotPriceResult)

	if len(overrides) != 2 {
		t.Fatalf("expected 2 overrides, got %v", len(overrides))
	}
	if overrides[0].AvailabilityZone == nil || *overrides[0].AvailabilityZone != "ap-southeast-5c" {
		t.Fatalf("expected cheapest availability zone first, got %v", overrides[0].AvailabilityZone)
	}
}

func TestBuildFleetLaunchTemplateOverridesReturnsEmptyWhenAllowedAzHasNoSpotPrice(t *testing.T) {
	iType := types.InstanceType("c8i.48xlarge")
	spotPriceResult := newTestSpotPriceResult(iType,
		map[string]float64{"ap-southeast-5a": 0.90})

	overrides := buildFleetLaunchTemplateOverrides([]types.InstanceType{iType}, []string{"ap-southeast-5c"}, spotPriceResult)

	if len(overrides) != 0 {
		t.Fatalf("expected no overrides, got %v", len(overrides))
	}
}

func newTestSpotPriceResult(iType types.InstanceType, azPrices map[string]float64) LookupEc2SpotPriceResult {
	result := newSpotPriceResult([]types.InstanceType{iType})
	for azName, price := range azPrices {
		result[iType].Azs[azName] = &LookupEc2SpotPriceAz{
			AzName:   azName,
			CurPrice: price,
		}
	}
	return result
}
