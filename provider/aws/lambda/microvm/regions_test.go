/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"github.com/mikeb26/spotsh/provider"
)

const (
	testRegion = "us-east-1"
	testWest   = "us-west-2"
	testEmpty  = "me-south-1"
	apiPath    = "/2025-09-09"
)

const testRegionsXML = `<DescribeRegionsResponse><regionInfo>
  <item><regionName>us-west-2</regionName><optInStatus>opt-in-not-required</optInStatus></item>
  <item><regionName>ap-east-1</regionName><optInStatus>not-opted-in</optInStatus></item>
  <item><regionName>me-south-1</regionName><optInStatus>opted-in</optInStatus></item>
  <item><regionName>us-east-1</regionName><optInStatus>opt-in-not-required</optInStatus></item>
</regionInfo></DescribeRegionsResponse>`

func localLambda(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	dir := t.TempDir()
	for key, value := range map[string]string{
		"HOME":                                dir,
		"XDG_CONFIG_HOME":                     filepath.Join(dir, "xdg"),
		"AWS_CONFIG_FILE":                     filepath.Join(dir, "config"),
		"AWS_SHARED_CREDENTIALS_FILE":         filepath.Join(dir, "credentials"),
		"AWS_PROFILE":                         "",
		"AWS_DEFAULT_PROFILE":                 "",
		"AWS_REGION":                          testRegion,
		"AWS_DEFAULT_REGION":                  "",
		"AWS_ACCESS_KEY_ID":                   "test",
		"AWS_SECRET_ACCESS_KEY":               "test",
		"AWS_SESSION_TOKEN":                   "",
		"AWS_EC2_METADATA_DISABLED":           "true",
		"AWS_IGNORE_CONFIGURED_ENDPOINT_URLS": "false",
		"AWS_ENDPOINT_URL":                    server.URL,
		"AWS_MAX_ATTEMPTS":                    "1",
	} {
		t.Setenv(key, value)
	}
	for _, service := range []string{"EC2", "LAMBDA_MICROVMS", "S3", "IAM", "STS"} {
		t.Setenv("AWS_ENDPOINT_URL_"+service, server.URL)
	}
}

func describeRegionsResponse(t *testing.T, w http.ResponseWriter, req *http.Request) {
	t.Helper()
	if err := req.ParseForm(); err != nil {
		t.Errorf("parse EC2 request: %v", err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if action, all := req.Form.Get("Action"), req.Form.Get("AllRegions"); action != "DescribeRegions" || all != "false" {
		t.Errorf("unexpected EC2 request: Action=%q AllRegions=%q", action, all)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/xml")
	io.WriteString(w, testRegionsXML)
}

func managedImagesRegion(t *testing.T, req *http.Request) provider.RegionID {
	t.Helper()
	if req.Method != http.MethodGet || req.URL.Path != apiPath+"/managed-microvm-images" || req.URL.Query().Get("maxResults") != "1" {
		t.Errorf("unexpected MicroVM probe %s %s", req.Method, req.URL)
	}
	credential, _, _ := strings.Cut(strings.TrimPrefix(req.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential="), ",")
	scope := strings.Split(credential, "/")
	if len(scope) != 5 || scope[0] != "test" {
		t.Error("request was not signed with the fixture credentials")
		return ""
	}
	return provider.RegionID(scope[2])
}

func managedImagesResponse(w http.ResponseWriter, region provider.RegionID) {
	w.Header().Set("Content-Type", "application/json")
	if region == testEmpty {
		io.WriteString(w, `{"items":[]}`)
		return
	}
	fmt.Fprintf(w, `{"items":[{"name":%q}]}`, "al2023-"+string(region))
}

func TestMicroVMRegionPrecedenceOffline(t *testing.T) {
	checks := make(chan provider.RegionID, 10)
	localLambda(t, func(w http.ResponseWriter, req *http.Request) {
		region := managedImagesRegion(t, req)
		checks <- region
		managedImagesResponse(w, region)
	})
	ctx := context.Background()
	p := New()
	check := func(requested, want provider.RegionID) {
		t.Helper()
		got, err := p.ResolveRegion(ctx, requested)
		if got != want || err != nil {
			t.Fatalf("ResolveRegion(%q) = %q, %v, want %q", requested, got, err, want)
		}
		select {
		case region := <-checks:
			if region != want {
				t.Errorf("probe signed for %q, want %q", region, want)
			}
		default:
			t.Error("no managed image probe")
		}
	}
	check("", testRegion)
	file, err := p.settingsFile()
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Save(settings{DefaultRegion: testWest}); err != nil {
		t.Fatal(err)
	}
	check("", testWest)
	check(testRegion, testRegion)
	t.Setenv("AWS_REGION", "")
	check("", testWest)
	check(testRegion, testRegion)
	if _, err := p.ResolveRegion(ctx, testEmpty); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("unsupported region error = %v", err)
	}
	<-checks
	if err := file.Save(settings{}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.ResolveRegion(ctx, ""); !errors.Is(err, errNoRegion) {
		t.Fatalf("no region error = %v", err)
	}
	t.Setenv("AWS_PROFILE", "missing-microvm-profile")
	if p := New(); p.ID() != "aws/lambda/microvm" {
		t.Fatalf("offline provider ID = %q", p.ID())
	}
	if _, err := p.ResolveRegion(ctx, testRegion); err == nil {
		t.Fatal("missing AWS profile unexpectedly worked")
	}
	if _, err := p.ResolveRegion(ctx, "all"); !errors.Is(err, errAllRegions) {
		t.Fatalf("aggregate region error = %v", err)
	}
	if _, err := p.ResolveRegion(ctx, "../bad-region"); err == nil || !strings.Contains(err.Error(), "invalid MicroVM region") {
		t.Fatalf("invalid region error = %v", err)
	}
	if len(checks) != 0 {
		t.Error("unexpected MicroVM probes")
	}
}

func TestMicroVMListRegionsOffline(t *testing.T) {
	var lists atomic.Int32
	regions := make(chan provider.RegionID, 6)
	localLambda(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPost {
			lists.Add(1)
			describeRegionsResponse(t, w, req)
			return
		}
		region := managedImagesRegion(t, req)
		regions <- region
		managedImagesResponse(w, region)
	})
	t.Setenv("AWS_REGION", "")
	p := New()
	got, err := p.ListRegions(context.Background())
	if err != nil || !slices.Equal(got, []provider.RegionID{testRegion, testWest}) {
		t.Fatalf("ListRegions = %v, %v", got, err)
	}
	if lists.Load() != 1 {
		t.Errorf("EC2 DescribeRegions calls = %d, want 1", lists.Load())
	}
	close(regions)
	var probes []provider.RegionID
	for region := range regions {
		probes = append(probes, region)
	}
	slices.Sort(probes)
	if want := []provider.RegionID{testEmpty, testRegion, testWest}; !slices.Equal(probes, want) {
		t.Errorf("probed regions = %v, want %v", probes, want)
	}
	if _, err := os.Stat(os.Getenv("XDG_CONFIG_HOME")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("fresh-home enumeration wrote config: %v", err)
	}
}

func TestMicroVMRegionProbeFailuresOffline(t *testing.T) {
	for _, scenario := range []string{"permission", "transport", "cancellation"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			localLambda(t, func(w http.ResponseWriter, req *http.Request) {
				if req.Method == http.MethodPost {
					describeRegionsResponse(t, w, req)
					return
				}
				region := managedImagesRegion(t, req)
				if region != testWest {
					managedImagesResponse(w, region)
					return
				}
				switch scenario {
				case "permission":
					w.Header().Set("Content-Type", "application/json")
					w.Header().Set("X-Amzn-Errortype", "AccessDeniedException")
					w.WriteHeader(http.StatusForbidden)
					io.WriteString(w, `{"message":"denied by fixture"}`)
				case "transport":
					conn, _, err := http.NewResponseController(w).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					conn.Close()
				case "cancellation":
					cancel()
					<-req.Context().Done()
				}
			})
			regions, err := New().ListRegions(ctx)
			if regions != nil || err == nil {
				t.Fatalf("ListRegions = %v, %v, want error for %s", regions, err, testWest)
			}
			if scenario != "cancellation" && !strings.Contains(err.Error(), testWest) {
				t.Errorf("probe error does not identify %s: %v", testWest, err)
			}
			switch scenario {
			case "permission":
				var apiErr smithy.APIError
				if !errors.As(err, &apiErr) || apiErr.ErrorCode() != "AccessDeniedException" {
					t.Fatalf("expected permission error, got %v", err)
				}
			case "transport":
				var sendErr *smithyhttp.RequestSendError
				if !errors.As(err, &sendErr) {
					t.Fatalf("expected transport error, got %v", err)
				}
			case "cancellation":
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("expected cancellation, got %v", err)
				}
			}
		})
	}
}
