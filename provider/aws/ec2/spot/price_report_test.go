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
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/mikeb26/spotsh/provider"
)

func TestSpotPriceReportOffline(t *testing.T) {
	const emptyRegion provider.RegionID = "eu-west-1"
	spotTestAWS(t, spotTestEast, func(w http.ResponseWriter, r *http.Request) {
		region := spotTestSigningRegion(r)
		switch action := r.Form.Get("Action"); action {
		case "DescribeSpotPriceHistory":
			if r.Form.Get("InstanceType.1") != "c6a.large" ||
				r.Form.Get("InstanceType.2") != "c6a.xlarge" || r.Form.Get("InstanceType.3") != "" {
				t.Errorf("pricing request did not use saved types: %v", r.Form)
			}
			if region == emptyRegion {
				fmt.Fprint(w, `<DescribeSpotPriceHistoryResponse/>`)
				return
			}
			xlarge := "0.04"
			if region == spotTestWest {
				xlarge = "0.06"
			}
			fmt.Fprintf(w, `<DescribeSpotPriceHistoryResponse><spotPriceHistorySet>
<item><instanceType>c6a.large</instanceType><availabilityZone>%[1]sb</availabilityZone><availabilityZoneId>%[1]s-az2</availabilityZoneId><spotPrice>0.05</spotPrice></item>
<item><instanceType>c6a.large</instanceType><availabilityZone>%[1]sa</availabilityZone><spotPrice>0.03</spotPrice></item>
<item><instanceType>c6a.xlarge</instanceType><availabilityZone>%[1]sa</availabilityZone><spotPrice>%[2]s</spotPrice></item>
</spotPriceHistorySet></DescribeSpotPriceHistoryResponse>`, region, xlarge)
		case "GetSpotPlacementScores":
			if region == emptyRegion {
				t.Error("placement scores requested for region without quotes")
			}
			fmt.Fprintf(w, `<GetSpotPlacementScoresResponse><spotPlacementScoreSet>
<item><availabilityZoneId>%s-az2</availabilityZoneId><score>9</score></item>
</spotPlacementScoreSet></GetSpotPlacementScoresResponse>`, region)
		default:
			t.Errorf("unexpected EC2 action %q", action)
			w.WriteHeader(http.StatusBadRequest)
		}
	})

	p := New()
	file, err := p.settingsFile()
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Save(settings{InstanceTypes: []types.InstanceType{"c6a.large", "c6a.xlarge"}}); err != nil {
		t.Fatal(err)
	}
	var backend provider.Provider = p
	regions := []provider.RegionID{spotTestWest, emptyRegion, spotTestEast}

	const header = "INSTANCE_TYPE,AZ,SPOT_PRICE,VCPU_PRICE,SCORE\n"
	cases := []struct {
		name string
		args provider.PriceArgs
		want string
	}{
		{
			name: "hourly",
			args: (*PriceArgs)(nil),
			want: header +
				"c6a.large,us-east-1a,0.03,1.5,\nc6a.large,us-west-2a,0.03,1.5,\n" +
				"c6a.xlarge,us-east-1a,0.04,1,\nc6a.xlarge,us-west-2a,0.06,1.5,\n",
		},
		{
			name: "per-vCPU with all zones",
			args: &PriceArgs{AllAZs: true, SortVCPU: true},
			want: header +
				"c6a.xlarge,us-east-1a,0.04,1,\nc6a.large,us-east-1a,0.03,1.5,\n" +
				"c6a.large,us-west-2a,0.03,1.5,\nc6a.xlarge,us-west-2a,0.06,1.5,\n" +
				"c6a.large,us-east-1b,0.05,2.5,9\nc6a.large,us-west-2b,0.05,2.5,9\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := backend.Prices(t.Context(), regions, provider.PriceOptions{CSV: true}, tc.args)
			if err != nil || got != tc.want {
				t.Fatalf("CSV report = %q, %v\nwant %q", got, err, tc.want)
			}
		})
	}

	table, err := backend.Prices(t.Context(), regions, provider.PriceOptions{}, &PriceArgs{AllAZs: true, SortVCPU: true})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(table, "\n"), "\n")
	wantTable := [][]string{
		{"INSTANCE_TYPE", "AZ", "SPOT_PRICE", "VCPU_PRICE", "SCORE"},
		{"c6a.xlarge", "us-east-1a", "$0.04/hr", "1¢/vcpu_hr", "-"},
		{"c6a.large", "us-east-1a", "$0.03/hr", "1.5¢/vcpu_hr", "-"},
		{"c6a.large", "us-west-2a", "$0.03/hr", "1.5¢/vcpu_hr", "-"},
		{"c6a.xlarge", "us-west-2a", "$0.06/hr", "1.5¢/vcpu_hr", "-"},
		{"c6a.large", "us-east-1b", "$0.05/hr", "2.5¢/vcpu_hr", "9/10"},
		{"c6a.large", "us-west-2b", "$0.05/hr", "2.5¢/vcpu_hr", "9/10"},
	}
	if len(lines) != len(wantTable) {
		t.Fatalf("table report has %d lines, want %d:\n%s", len(lines), len(wantTable), table)
	}
	for i, line := range lines {
		if fields := strings.Fields(line); !slices.Equal(fields, wantTable[i]) {
			t.Errorf("table line %d = %v, want %v", i+1, fields, wantTable[i])
		}
	}

	single, err := backend.Prices(t.Context(), []provider.RegionID{spotTestWest}, provider.PriceOptions{CSV: true}, nil)
	wantSingle := header + "c6a.large,us-west-2a,0.03,1.5,\nc6a.xlarge,us-west-2a,0.06,1.5,\n"
	if err != nil || single != wantSingle {
		t.Errorf("single-region CSV = %q, %v, want %q", single, err, wantSingle)
	}
	if report, err := backend.Prices(t.Context(), []provider.RegionID{emptyRegion}, provider.PriceOptions{}, nil); report != "" ||
		!errors.Is(err, errNoPriceQuotes) || !strings.Contains(err.Error(), string(emptyRegion)) {
		t.Errorf("report without quotes = %q, %v", report, err)
	}
}

type foreignPriceArgs struct{}

func (foreignPriceArgs) ProviderID() provider.ProviderID { return ID }

func TestSpotPriceReportInvalidArgsOffline(t *testing.T) {
	spotTestAWS(t, spotTestEast, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected EC2 action %q", r.Form.Get("Action"))
		w.WriteHeader(http.StatusBadRequest)
	})
	p := New()
	opts := provider.PriceOptions{}
	if report, err := p.Prices(t.Context(), []provider.RegionID{spotTestEast}, opts, foreignPriceArgs{}); report != "" ||
		!errors.Is(err, errPriceArgsType) {
		t.Errorf("report for mismatched arguments = %q, %v", report, err)
	}
	if report, err := p.Prices(t.Context(), nil, opts, nil); report != "" || !errors.Is(err, errNoPriceRegions) {
		t.Errorf("report for empty region list = %q, %v", report, err)
	}
}

func TestSpotPriceReportConcurrentOffline(t *testing.T) {
	for _, mode := range []string{"success", "cancel", "failure"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			started := make(chan provider.RegionID, 2)
			release := make(chan struct{})
			westCanceled := make(chan struct{})
			spotTestAWS(t, spotTestEast, func(w http.ResponseWriter, r *http.Request) {
				region := spotTestSigningRegion(r)
				switch action := r.Form.Get("Action"); action {
				case "DescribeSpotPriceHistory":
					if r.Form.Get("InstanceType.1") != "c6a.large" || r.Form.Get("InstanceType.2") != "" {
						t.Errorf("requested types = %v, want only c6a.large", r.Form)
					}
					started <- region
					if mode == "cancel" || (mode == "failure" && region == spotTestWest) {
						<-r.Context().Done()
						if region == spotTestWest {
							close(westCanceled)
						}
						return
					}
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
					if mode == "failure" {
						writeInventoryDenied(w)
						return
					}
					fmt.Fprintf(w, `<DescribeSpotPriceHistoryResponse><spotPriceHistorySet><item>
<instanceType>c6a.large</instanceType><availabilityZone>%sa</availabilityZone><spotPrice>0.04</spotPrice>
</item></spotPriceHistorySet></DescribeSpotPriceHistoryResponse>`, region)
				case "GetSpotPlacementScores":
					fmt.Fprint(w, `<GetSpotPlacementScoresResponse/>`)
				default:
					t.Errorf("unexpected EC2 action %q in %s", action, region)
					w.WriteHeader(http.StatusBadRequest)
				}
			})

			args := &PriceArgs{InstanceTypes: []types.InstanceType{"c6a.large"}}
			regions := []provider.RegionID{spotTestEast, spotTestWest}
			var report string
			var err error
			done := make(chan struct{})
			go func() {
				defer close(done)
				report, err = New().Prices(ctx, regions, provider.PriceOptions{CSV: true}, args)
			}()
			var seen []provider.RegionID
			for range regions {
				select {
				case region := <-started:
					seen = append(seen, region)
				case <-ctx.Done():
					<-done
					t.Fatalf("price requests did not overlap, started %v", seen)
				}
			}
			slices.Sort(seen)
			if !slices.Equal(seen, regions) {
				t.Errorf("requests started in %v, want %v", seen, regions)
			}
			if mode == "cancel" {
				cancel()
			}
			close(release)
			<-done
			switch mode {
			case "success":
				const want = "INSTANCE_TYPE,AZ,SPOT_PRICE,VCPU_PRICE,SCORE\nc6a.large,us-east-1a,0.04,2,\nc6a.large,us-west-2a,0.04,2,\n"
				if report != want || err != nil {
					t.Errorf("concurrent CSV report = %q, %v, want %q", report, err, want)
				}
			case "cancel":
				if report != "" || !errors.Is(err, context.Canceled) {
					t.Errorf("canceled report = %q, %v, want context.Canceled", report, err)
				}
			case "failure":
				if report != "" || err == nil || !strings.Contains(err.Error(), string(spotTestEast)+": ") ||
					!strings.Contains(err.Error(), "UnauthorizedOperation") {
					t.Errorf("failed report = %q, %v, want named EC2 error", report, err)
				}
				select {
				case <-westCanceled:
				case <-ctx.Done():
					t.Error("price failure did not cancel the other EC2 request")
				}
			}
		})
	}
}
