/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/mikeb26/spotsh/internal/config"
	"github.com/mikeb26/spotsh/provider"
)

func TestSpotConfigureKey(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	spotTestAWS(t, "", func(w http.ResponseWriter, r *http.Request) {
		switch r.Form.Get("Action") {
		case "DescribeKeyPairs":
			if got := spotTestSigningRegion(r); got != spotTestEast {
				t.Errorf("key lookup signed for %q, want %s", got, spotTestEast)
			}
			fmt.Fprint(w, spotTestKeyXML)
		default:
			respondSpotTestRegions(t, w, r)
		}
	})
	const prefs = `{"Os":"debian13","KeyPairs":{"us-east-1":"old-east","us-west-2":"old-west"},"SecurityGroups":{"us-east-1":"sg-east","us-west-2":"sg-west"}}`
	legacy, err := config.LegacyPath()
	if err != nil {
		t.Fatal(err)
	}
	writeSpotSettingsFixture(t, legacy, prefs)
	p := New()
	var out bytes.Buffer
	// The small buffer prefetches the following editor's first answer.
	in := bufio.NewReaderSize(strings.NewReader("\n\nyes\nnew-east\n\n\n\nnext editor\n"), 32)
	if err := p.Configure(context.Background(), spotTestEast, in, &out); err != nil {
		t.Fatalf("Configure: %v\n%s", err, &out)
	}
	if next, err := in.ReadString('\n'); err != nil || next != "next editor\n" {
		t.Fatalf("next editor input = %q, %v", next, err)
	}
	for _, want := range []string{"Default region [none configured]", "in us-east-1", string(DefaultInstanceTypes[0]), "old-east", "new-key (<not present>)", "sg-east", "$0.08/hour", "64 Change?"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q from output:\n%s", want, &out)
		}
	}
	saved, err := p.loadSettings()
	if err != nil || saved.DefaultRegion != "" || saved.KeyPairs[spotTestEast] != "new-east" || saved.KeyPairs[spotTestWest] != "old-west" || saved.SecurityGroups[spotTestWest] != "sg-west" {
		t.Fatalf("saved Spot settings = %+v, %v", saved, err)
	}
	if len(saved.InstanceTypes) != 0 || saved.MaxSpotPrice != "" || saved.RootVolSizeInGiB != 0 {
		t.Fatalf("unedited launch defaults were saved as overrides: %+v", saved)
	}
	if data, err := os.ReadFile(legacy); err != nil || string(data) != prefs {
		t.Fatalf("legacy preferences = %q, %v", data, err)
	}
	global, err := config.GlobalFile()
	if err != nil {
		t.Fatal(err)
	}
	if settings, err := global.Load(); err != nil || settings.DefaultOS != "debian13" {
		t.Fatalf("global settings after Spot save = %+v, %v", settings, err)
	}
}

func TestSpotConfigureEnteredRegion(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	spotTestAWS(t, "", func(w http.ResponseWriter, r *http.Request) {
		if got := spotTestSigningRegion(r); got != spotTestWest {
			t.Errorf("%s signed for %q, want %s", r.Form.Get("Action"), got, spotTestWest)
		}
		switch r.Form.Get("Action") {
		case "DescribeVpcs":
			fmt.Fprint(w, `<DescribeVpcsResponse><vpcSet><item><vpcId>vpc-west</vpcId><isDefault>true</isDefault></item></vpcSet></DescribeVpcsResponse>`)
		case "DescribeSecurityGroups":
			fmt.Fprint(w, `<DescribeSecurityGroupsResponse><securityGroupInfo><item><groupId>sg-default</groupId><groupName>default</groupName><vpcId>vpc-west</vpcId></item></securityGroupInfo></DescribeSecurityGroupsResponse>`)
		default:
			respondSpotTestRegions(t, w, r)
		}
	})
	p := New()
	var out bytes.Buffer
	in := strings.NewReader("us-west-2\ny\nc6a.large, m6a.large\n\ny\nsg-other\ny\n$0.21/hour\ny\n96\n")
	if err := p.Configure(context.Background(), "", in, &out); err != nil {
		t.Fatalf("Configure: %v\n%s", err, &out)
	}
	if !strings.Contains(out.String(), "Default security group id: sg-default") || !strings.Contains(out.String(), "VPC vpc-west (default: true)") {
		t.Errorf("missing regional security group output:\n%s", &out)
	}
	saved, err := p.loadSettings()
	if err != nil || saved.DefaultRegion != spotTestWest || saved.SecurityGroups[spotTestWest] != "sg-other" || saved.MaxSpotPrice != "0.21" || saved.RootVolSizeInGiB != 96 || !slices.Equal(saved.InstanceTypes, []types.InstanceType{"c6a.large", "m6a.large"}) {
		t.Fatalf("saved Spot settings = %+v, %v", saved, err)
	}

	// Explicit resets clear overrides. Blank answers keep the previous values.
	t.Setenv("AWS_REGION", string(spotTestWest))
	in = strings.NewReader("-\n\n\n\n\ny\n0\n")
	if err := p.Configure(t.Context(), "", in, io.Discard); err != nil {
		t.Fatal(err)
	}
	saved, err = p.loadSettings()
	if err != nil || saved.DefaultRegion != "" || saved.RootVolSizeInGiB != 0 || saved.MaxSpotPrice != "0.21" || saved.SecurityGroups[spotTestWest] != "sg-other" {
		t.Fatalf("Spot settings after reset = %+v, %v", saved, err)
	}
}

func TestSpotConfigureAbort(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	spotTestAWS(t, spotTestWest, func(w http.ResponseWriter, r *http.Request) {
		respondSpotTestRegions(t, w, r)
	})
	const original = `{"DefaultRegion":"us-west-2","SecurityGroups":{"us-east-1":"sg-east"}}`
	p := New()
	file, err := p.settingsFile()
	if err != nil {
		t.Fatal(err)
	}
	writeSpotSettingsFixture(t, file.Path, original)
	for _, tc := range []struct {
		name, input, want string
	}{
		{"incomplete", "us-east-1\ny\nc6a.large\n", "EOF"},
		{"disabled default", "ap-east-1\n", "not enabled"},
		{"invalid volume size", "us-east-1\n\n\n\ny\n$0.12/hour\ny\ninvalid\n", "invalid root volume size"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := p.Configure(context.Background(), spotTestEast, strings.NewReader(tc.input), io.Discard)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Configure error = %v, want %s", err, tc.want)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	err = p.Configure(ctx, spotTestEast, cancelSpotTestInput{cancel}, io.Discard)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Configure canceled error = %v", err)
	}
	if data, err := os.ReadFile(file.Path); err != nil || string(data) != original {
		t.Fatalf("Spot settings after abort = %q, %v", data, err)
	}
}

type cancelSpotTestInput struct{ cancel context.CancelFunc }

func (in cancelSpotTestInput) Read(p []byte) (int, error) {
	in.cancel()
	return copy(p, "\n"), nil
}

func TestSpotConfigureConcurrentRegions(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	requests := make(chan provider.RegionID, 2)
	release := make(chan struct{})
	spotTestAWS(t, spotTestEast, func(w http.ResponseWriter, r *http.Request) {
		switch r.Form.Get("Action") {
		case "DescribeKeyPairs":
			requests <- spotTestSigningRegion(r)
			select {
			case <-release:
				fmt.Fprint(w, spotTestKeyXML)
			case <-r.Context().Done():
			}
		default:
			respondSpotTestRegions(t, w, r)
		}
	})
	p := New()
	file, err := p.settingsFile()
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Save(settings{SecurityGroups: map[provider.RegionID]string{spotTestEast: "sg-east", spotTestWest: "sg-west"}}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	results := make(chan error, 2)
	for _, region := range []provider.RegionID{spotTestEast, spotTestWest} {
		go func() {
			in := strings.NewReader(fmt.Sprintf("\n\ny\nkey-%s\n\n\n\n", region))
			results <- p.Configure(ctx, region, in, io.Discard)
		}()
	}
	var called []provider.RegionID
	for range 2 {
		select {
		case region := <-requests:
			called = append(called, region)
		case <-ctx.Done():
			t.Fatalf("regional lookups did not overlap, got %v", called)
		}
	}
	close(release)
	slices.Sort(called)
	if !slices.Equal(called, []provider.RegionID{spotTestEast, spotTestWest}) {
		t.Errorf("key lookup signing regions = %v", called)
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Errorf("concurrent Configure: %v", err)
		}
	}
	saved, err := file.Load()
	if err != nil || saved.KeyPairs[spotTestEast] != "key-us-east-1" || saved.KeyPairs[spotTestWest] != "key-us-west-2" {
		t.Fatalf("concurrent saved settings = %+v, %v", saved, err)
	}
}

const spotTestKeyXML = `<DescribeKeyPairsResponse><keySet><item><keyPairId>key-1</keyPairId><keyName>new-key</keyName></item></keySet></DescribeKeyPairsResponse>`

func spotTestSigningRegion(r *http.Request) provider.RegionID {
	_, credentials, _ := strings.Cut(r.Header.Get("Authorization"), "Credential=")
	parts := strings.SplitN(credentials, "/", 4)
	if len(parts) < 3 {
		return ""
	}
	return provider.RegionID(parts[2])
}
