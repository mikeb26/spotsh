/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mikeb26/spotsh/cmd/spotsh/backend"
	"github.com/mikeb26/spotsh/provider"
)

type priceFixtureProvider struct {
	reportFixtureProvider
	listCalls, priceCalls int
	regions               []provider.RegionID
	csv                   bool
	listErr, priceErr     error
}

func (p *priceFixtureProvider) ListRegions(context.Context) ([]provider.RegionID, error) {
	p.listCalls++
	return []provider.RegionID{"other-region", "fixture-region"}, p.listErr
}

const fixturePrices = "price text\n\n   "

func (p *priceFixtureProvider) Prices(_ context.Context, regions []provider.RegionID, opts provider.PriceOptions, args provider.PriceArgs) (string, error) {
	p.priceCalls++
	p.regions, p.csv = regions, opts.CSV
	if args != nil {
		return "", fmt.Errorf("unexpected pricing args %v", args)
	}
	return fixturePrices, p.priceErr
}

func TestCommonPriceReportOffline(t *testing.T) {
	c, _, out, errOut := newDispatchFixture(t)
	c.checkUpgrade = nil
	p := &priceFixtureProvider{}
	c.backends = []backend.Backend{{Provider: p}}
	for _, tt := range []struct {
		args      string
		regions   []provider.RegionID
		listCalls int
		csv       bool
	}{
		{args: "price", regions: []provider.RegionID{"fixture-region"}},
		{args: "price --output table", regions: []provider.RegionID{"fixture-region"}},
		{args: "--region all price --output csv", regions: []provider.RegionID{"other-region", "fixture-region"}, listCalls: 1, csv: true},
	} {
		out.Reset()
		p.priceCalls = 0
		args := append([]string{"--backend", string(p.ID())}, strings.Fields(tt.args)...)
		if err := c.run(args); err != nil {
			t.Fatal(err)
		}
		if p.priceCalls != 1 || p.listCalls != tt.listCalls || !slices.Equal(p.regions, tt.regions) || p.csv != tt.csv {
			t.Fatalf("%s: list calls %d, price calls %d, regions %v, CSV %t", tt.args, p.listCalls, p.priceCalls, p.regions, p.csv)
		}
		if out.String() != fixturePrices {
			t.Fatalf("price output = %q, want %q", out, fixturePrices)
		}
	}

	out.Reset()
	args := []string{"--backend", string(p.ID()), "help"}
	if err := c.run(args); err != nil || !strings.Contains(out.String(), "  price ") {
		t.Fatalf("help omitted price: %v\n%s", err, out)
	}
	p.priceErr = fmt.Errorf("pricing unavailable: %w", errors.ErrUnsupported)
	if err := c.run([]string{"--backend", string(p.ID()), "price"}); !errors.Is(err, errors.ErrUnsupported) || p.priceCalls != 2 {
		t.Fatalf("unsupported price returned %v after %d calls", err, p.priceCalls)
	}
	p.listErr = errors.New("fixture enumeration failed")
	if err := c.run([]string{"--backend", string(p.ID()), "--region", "all", "price"}); !errors.Is(err, p.listErr) || p.priceCalls != 2 || p.listCalls != 2 {
		t.Fatalf("failed enumeration returned %v after %d list and %d price calls", err, p.listCalls, p.priceCalls)
	}
	c.checkUpgrade = func() bool {
		t.Fatal("invalid output must fail before checking for upgrades")
		return false
	}
	for _, format := range []string{"unknown", ""} {
		errOut.Reset()
		err := c.run([]string{"--backend", string(p.ID()), "price", "--output", format})
		if !errors.Is(err, errPriceOutput) || p.priceCalls != 2 || errOut.Len() != 0 {
			t.Fatalf("invalid output returned %v after %d price calls, stderr = %q", err, p.priceCalls, errOut)
		}
	}
}

func TestSpotCLIPriceReportOffline(t *testing.T) {
	var enumerations atomic.Int32
	c, out := newSpotReportCLI(t, func(w http.ResponseWriter, r *http.Request, region string) {
		switch action := r.Form.Get("Action"); action {
		case "DescribeRegions":
			enumerations.Add(1)
			fmt.Fprint(w, twoReportRegions)
		case "DescribeSpotPriceHistory":
			first := r.Form.Get("InstanceType.1")
			second := r.Form.Get("InstanceType.2")
			if first == "c6i.large" && second == "" {
				fmt.Fprintf(w, "<DescribeSpotPriceHistoryResponse><spotPriceHistorySet><item><instanceType>%s</instanceType><availabilityZone>%sa</availabilityZone><spotPrice>0.02</spotPrice></item></spotPriceHistorySet></DescribeSpotPriceHistoryResponse>", first, region)
				return
			}
			if first != "c6a.large" || second != "c6a.xlarge" {
				t.Errorf("pricing request omitted saved instance types: %q, %q", first, second)
			}
			price := "0.06"
			if region == "us-east-1" {
				price = "0.04"
			}
			fmt.Fprintf(w, `<DescribeSpotPriceHistoryResponse><spotPriceHistorySet>
<item><instanceType>c6a.xlarge</instanceType><availabilityZone>%[1]sa</availabilityZone><spotPrice>%[2]s</spotPrice></item>
<item><instanceType>c6a.large</instanceType><availabilityZone>%[1]sb</availabilityZone><availabilityZoneId>%[1]s-az2</availabilityZoneId><spotPrice>0.05</spotPrice></item>
<item><instanceType>c6a.large</instanceType><availabilityZone>%[1]sa</availabilityZone><spotPrice>0.03</spotPrice></item>
</spotPriceHistorySet></DescribeSpotPriceHistoryResponse>`, region, price)
		case "GetSpotPlacementScores":
			fmt.Fprintf(w, `<GetSpotPlacementScoresResponse><spotPlacementScoreSet>
<item><availabilityZoneId>%s-az2</availabilityZoneId><score>9</score></item>
</spotPlacementScoreSet></GetSpotPlacementScoresResponse>`, region)
		default:
			unexpectedEC2Action(t, w, action)
		}
	})
	if err := c.run([]string{"price"}); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.Contains(got, "VCPU_PRICE") || !strings.Contains(got, "us-west-2a") ||
		strings.Contains(got, "us-west-2b") || strings.Contains(got, "us-east-1") {
		t.Fatalf("unexpected single-region table %q", got)
	}

	const header = "INSTANCE_TYPE,AZ,SPOT_PRICE,VCPU_PRICE,SCORE\n"
	for _, tt := range []struct {
		args, rows string
	}{
		{"--region all price --output csv",
			"c6a.large,us-east-1a,0.03,1.5,\nc6a.large,us-west-2a,0.03,1.5,\nc6a.xlarge,us-east-1a,0.04,1,\nc6a.xlarge,us-west-2a,0.06,1.5,\n"},
		{"--region all price --output csv --all-azs --sort-vcpu",
			"c6a.xlarge,us-east-1a,0.04,1,\nc6a.large,us-east-1a,0.03,1.5,\nc6a.large,us-west-2a,0.03,1.5,\n" +
				"c6a.xlarge,us-west-2a,0.06,1.5,\nc6a.large,us-east-1b,0.05,2.5,9\nc6a.large,us-west-2b,0.05,2.5,9\n"},
		{"--region us-east-1 price --output csv --types c6i.large", "c6i.large,us-east-1a,0.02,1,\n"},
	} {
		t.Run(tt.args, func(t *testing.T) {
			out.Reset()
			enumerations.Store(0)
			if err := c.run(strings.Fields(tt.args)); err != nil {
				t.Fatal(err)
			}
			if got := out.String(); got != header+tt.rows {
				t.Fatalf("CSV output:\n%s\nwant:\n%s%s", got, header, tt.rows)
			}
			if got := enumerations.Load(); got != 1 {
				t.Fatalf("region enumerations = %d, want 1", got)
			}
		})
	}
}
