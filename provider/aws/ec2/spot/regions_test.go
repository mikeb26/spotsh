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
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/mikeb26/spotsh/provider"
)

const (
	spotTestEast     provider.RegionID = "us-east-1"
	spotTestWest     provider.RegionID = "us-west-2"
	spotTestDisabled provider.RegionID = "ap-east-1"
)

const spotTestRegionsXML = `<DescribeRegionsResponse><regionInfo>
  <item><regionName>us-west-2</regionName><optInStatus>opt-in-not-required</optInStatus></item>
  <item><regionName>ap-east-1</regionName><optInStatus>not-opted-in</optInStatus></item>
  <item><regionName>me-south-1</regionName><optInStatus>opted-in</optInStatus></item>
  <item><regionName>us-east-1</regionName><optInStatus>opt-in-not-required</optInStatus></item>
</regionInfo></DescribeRegionsResponse>`

func spotTestAWS(t *testing.T, region provider.RegionID, handler func(http.ResponseWriter, *http.Request)) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if err := req.ParseForm(); err != nil {
			t.Errorf("parse EC2 request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/xml")
		handler(w, req)
	}))
	t.Cleanup(server.Close)
	home := t.TempDir()
	for key, value := range map[string]string{
		"HOME":                        home,
		"XDG_CONFIG_HOME":             "",
		"AWS_CONFIG_FILE":             filepath.Join(home, "config"),
		"AWS_SHARED_CREDENTIALS_FILE": filepath.Join(home, "credentials"),
		"AWS_PROFILE":                 "", "AWS_DEFAULT_PROFILE": "", "AWS_DEFAULT_REGION": "", "AWS_REGION": string(region),
		"AWS_ACCESS_KEY_ID": "spot-test-key", "AWS_SECRET_ACCESS_KEY": "spot-test-secret", "AWS_SESSION_TOKEN": "",
		"AWS_EC2_METADATA_DISABLED": "true", "AWS_IGNORE_CONFIGURED_ENDPOINT_URLS": "false", "AWS_MAX_ATTEMPTS": "1",
		"AWS_ENDPOINT_URL": server.URL, "AWS_ENDPOINT_URL_EC2": server.URL, "AWS_ENDPOINT_URL_STS": server.URL,
	} {
		t.Setenv(key, value)
	}
}

func respondSpotTestRegions(t *testing.T, w http.ResponseWriter, req *http.Request) {
	t.Helper()
	if got := req.Form.Get("Action"); got != "DescribeRegions" {
		t.Errorf("EC2 action = %q, want DescribeRegions", got)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if got := req.Form.Get("AllRegions"); got != "false" {
		t.Errorf("DescribeRegions AllRegions = %q, want false", got)
	}
	fmt.Fprint(w, spotTestRegionsXML)
}

func TestSpotRegionPrecedence(t *testing.T) {
	spotTestAWS(t, spotTestEast, func(w http.ResponseWriter, r *http.Request) {
		respondSpotTestRegions(t, w, r)
	})
	ctx := context.Background()
	p := New()
	checkResolution := func(requested, want provider.RegionID) {
		t.Helper()
		if got, err := p.ResolveRegion(ctx, requested); got != want || err != nil {
			t.Fatalf("ResolveRegion(%q) = %q, %v, want %q", requested, got, err, want)
		}
	}
	checkResolution("", spotTestEast)
	file, err := p.settingsFile()
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Save(settings{DefaultRegion: spotTestWest}); err != nil {
		t.Fatal(err)
	}
	checkResolution("", spotTestWest)
	checkResolution(spotTestEast, spotTestEast)
	checkResolution("me-south-1", "me-south-1")
	if got, err := p.ResolveRegion(ctx, spotTestDisabled); got != "" || err == nil || !strings.Contains(err.Error(), "not enabled") {
		t.Fatalf("disabled region = %q, %v", got, err)
	}
	if got, err := p.ListRegions(ctx); err != nil || !slices.Equal(got, []provider.RegionID{spotTestEast, spotTestWest}) {
		t.Fatalf("ListRegions = %v, %v", got, err)
	}
	t.Setenv("AWS_REGION", "")
	checkResolution("", spotTestWest)
	checkResolution(spotTestEast, spotTestEast)
	if err := file.Save(settings{}); err != nil {
		t.Fatal(err)
	}
	if got, err := p.ResolveRegion(ctx, ""); got != "" || err == nil || !strings.Contains(err.Error(), "no EC2 region configured") {
		t.Fatalf("missing region = %q, %v", got, err)
	}
	if got, err := p.ListRegions(ctx); err != nil || !slices.Contains(got, spotTestWest) {
		t.Fatalf("ListRegions with no configured region = %v, %v", got, err)
	}
	t.Setenv("AWS_PROFILE", "missing-spot-profile")
	if _, err := p.ResolveRegion(ctx, spotTestEast); err == nil {
		t.Fatal("missing AWS profile unexpectedly worked")
	}
	if got, err := p.ResolveRegion(ctx, "all"); got != "" || err == nil || !strings.Contains(err.Error(), "single EC2 region") {
		t.Fatalf("aggregate region = %q, %v", got, err)
	}
}

func TestSpotRegionCancellation(t *testing.T) {
	started := make(chan struct{}, 1)
	spotTestAWS(t, spotTestEast, func(w http.ResponseWriter, r *http.Request) {
		if r.Form.Get("Action") != "DescribeRegions" {
			t.Errorf("unexpected EC2 action %s", r.Form.Get("Action"))
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		started <- struct{}{}
		<-r.Context().Done()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	p := New()
	result := make(chan error, 1)
	go func() {
		_, err := p.ResolveRegion(ctx, spotTestEast)
		result <- err
	}()
	select {
	case <-started:
		cancel()
	case <-ctx.Done():
		t.Fatal("region lookup never started")
	}
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled ResolveRegion error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ResolveRegion did not stop on cancellation")
	}
	if _, err := p.ListRegions(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ListRegions error = %v", err)
	}
}

func TestSpotRegionQueriesOffline(t *testing.T) {
	for _, test := range []struct {
		region      provider.RegionID
		want        []provider.RegionID
		discoveries int
	}{
		{"all", []provider.RegionID{spotTestEast, spotTestWest}, 2},
		{"me-south-1", []provider.RegionID{"me-south-1"}, 0},
	} {
		t.Run(string(test.region), func(t *testing.T) {
			var mu sync.Mutex
			seen := make(map[string][]provider.RegionID)
			spotTestAWS(t, test.region, func(w http.ResponseWriter, r *http.Request) {
				action, region := r.Form.Get("Action"), spotTestSigningRegion(r)
				mu.Lock()
				seen[action] = append(seen[action], region)
				mu.Unlock()
				switch action {
				case "DescribeRegions":
					respondSpotTestRegions(t, w, r)
				case "DescribeSpotPriceHistory":
					price, zone, next := "0.08", "a", ""
					switch token := r.Form.Get("NextToken"); token {
					case "":
						next = fmt.Sprintf("<nextToken>%s-prices</nextToken>", region)
					case string(region) + "-prices":
						price, zone = "0.04", "b"
						if region == spotTestWest {
							price = "0.02"
						}
					default:
						t.Errorf("price page token for %s = %q", region, token)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					fmt.Fprintf(w, `<DescribeSpotPriceHistoryResponse><spotPriceHistorySet><item>
						<instanceType>c6a.large</instanceType><availabilityZone>%s%s</availabilityZone>
						<availabilityZoneId>%s-az%s</availabilityZoneId><spotPrice>%s</spotPrice>
						</item></spotPriceHistorySet>%s</DescribeSpotPriceHistoryResponse>`, region, zone, region, zone, price, next)
				case "GetSpotPlacementScores":
					switch token := r.Form.Get("NextToken"); token {
					case "":
						fmt.Fprintf(w, `<GetSpotPlacementScoresResponse><nextToken>%s-scores</nextToken></GetSpotPlacementScoresResponse>`, region)
					case string(region) + "-scores":
						fmt.Fprintf(w, `<GetSpotPlacementScoresResponse><spotPlacementScoreSet><item>
							<availabilityZoneId>%s-azb</availabilityZoneId><score>8</score>
							</item></spotPlacementScoreSet></GetSpotPlacementScoresResponse>`, region)
					default:
						t.Errorf("placement score page token for %s = %q", region, token)
						w.WriteHeader(http.StatusBadRequest)
					}
				case "DescribeInstances", "DescribeKeyPairs":
					fmt.Fprintf(w, "<%sResponse/>", action)
				default:
					t.Errorf("unexpected EC2 action %q", action)
					w.WriteHeader(http.StatusBadRequest)
				}
			})
			cfg, err := config.LoadDefaultConfig(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			// Both queries must use the supplied config, including during discovery.
			t.Setenv("AWS_PROFILE", "missing-spot-profile")
			prices, err := LookupEc2SpotPrices(cfg, []types.InstanceType{"c6a.large", "c6a.xlarge"})
			if err != nil {
				t.Fatal(err)
			}
			cheapestRegion := test.want[len(test.want)-1]
			large, xlarge := prices.InstanceTypes["c6a.large"], prices.InstanceTypes["c6a.xlarge"]
			if prices.CheapestIType != large || large.CheapestRegion != large.Regions[string(cheapestRegion)] ||
				len(large.Regions) != len(test.want) || len(xlarge.Regions) != len(test.want) {
				t.Fatalf("unexpected merged pricing result: large=%+v, xlarge=%+v", large, xlarge)
			}
			for _, region := range test.want {
				if priced := large.Regions[string(region)]; priced == nil || len(priced.Azs) != 2 ||
					priced.CheapestAz == nil || priced.CheapestAz != priced.Azs[string(region)+"b"] || priced.CheapestAz.PlacementScore != 8 {
					t.Errorf("prices in %s = %+v, want two AZs with a placement score for the cheapest", region, priced)
				}
				if empty := xlarge.Regions[string(region)]; empty == nil || len(empty.Azs) != 0 || empty.CheapestAz != nil {
					t.Errorf("missing-price type in %s = %+v, want an empty regional entry", region, empty)
				}
			}
			if _, err := LookupEc2Spot(t.Context(), cfg, ""); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			defer mu.Unlock()
			if got := len(seen["DescribeRegions"]); got != test.discoveries {
				t.Errorf("DescribeRegions called %d times, want %d", got, test.discoveries)
			}
			for _, action := range []string{"DescribeSpotPriceHistory", "GetSpotPlacementScores", "DescribeInstances"} {
				want := test.want
				if action != "DescribeInstances" {
					want = append(slices.Clone(want), want...)
					slices.Sort(want)
				}
				got := seen[action]
				slices.Sort(got)
				if !slices.Equal(got, want) {
					t.Errorf("%s regions = %v, want %v", action, got, want)
				}
			}
		})
	}
}
