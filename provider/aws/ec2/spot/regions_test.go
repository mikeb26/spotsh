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
	"testing"
	"time"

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
