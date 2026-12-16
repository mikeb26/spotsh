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
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/cmd/spotsh/backend"
	"github.com/mikeb26/spotsh/provider"
	"github.com/mikeb26/spotsh/provider/aws/ec2/spot"
)

type reportFixtureProvider struct {
	provider.Provider
	instance  spotsh.Instance
	image     spotsh.Image
	extrasErr error
}

func (*reportFixtureProvider) ID() provider.ProviderID { return fixtureBackendID }

func (*reportFixtureProvider) ResolveRegion(context.Context, provider.RegionID) (provider.RegionID, error) {
	return "fixture-region", nil
}

func (p *reportFixtureProvider) ListInstances(context.Context, provider.RegionID) ([]spotsh.Instance, error) {
	return []spotsh.Instance{p.instance}, nil
}

func (p *reportFixtureProvider) ListImages(context.Context, provider.RegionID) ([]spotsh.Image, error) {
	return []spotsh.Image{p.image}, nil
}

const fixtureDetails = "    detail text  \n\n"
const fixtureExtras = "  extra text  \n\n"

func (p *reportFixtureProvider) ListExtras(context.Context, provider.RegionID, provider.ListArgs) (string, error) {
	return fixtureExtras, p.extrasErr
}

type reportFixtureInstance struct {
	spotsh.Instance
	detailErr error
}

func (reportFixtureInstance) ID() spotsh.InstanceID         { return "shell-id" }
func (reportFixtureInstance) SourceImageID() spotsh.ImageID { return "source-id" }
func (reportFixtureInstance) Name() (string, error)         { return "a shell", nil }
func (reportFixtureInstance) State() (spotsh.InstanceState, error) {
	return spotsh.InstanceStateRunning, nil
}

func (i reportFixtureInstance) Details(context.Context) (string, error) {
	return fixtureDetails, i.detailErr
}

type reportFixtureImage struct {
	spotsh.Image
	nameErr, stateErr, maxErr, usedErr error
}

func (reportFixtureImage) ID() spotsh.ImageID       { return "image-id" }
func (reportFixtureImage) Owner() spotsh.ImageOwner { return spotsh.ImageOwnerSelf }
func (i reportFixtureImage) Name() (string, error)  { return "disk image", i.nameErr }
func (i reportFixtureImage) State() (spotsh.ImageState, error) {
	return spotsh.ImageStateReady, i.stateErr
}
func (i reportFixtureImage) MaxCapacity() (uint64, error)  { return 20, i.maxErr }
func (i reportFixtureImage) UsedCapacity() (uint64, error) { return 0, i.usedErr }

func TestCommonInventoryReportOffline(t *testing.T) {
	c, _, out, _ := newDispatchFixture(t)
	c.checkUpgrade = nil
	p := &reportFixtureProvider{instance: reportFixtureInstance{}, image: reportFixtureImage{}}
	c.backends = []backend.Backend{{Provider: p}}
	args := []string{"--backend", string(p.ID()), "ls", "--all"}
	if err := c.run(args); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Region: fixture-region", "ID: shell-id", "Name: a shell", "State: running", "Source image ID: source-id", fixtureDetails,
		"ID: image-id", "Name: disk image", "State: ready", "Ownership: self", "Disk capacity: 20 bytes", "Estimated image storage: unknown", fixtureExtras,
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in inventory:\n%s", want, out)
		}
	}

	detailErr := errors.New("fixture details failed")
	extrasErr := errors.New("fixture extras failed")
	fieldErr := errors.New("fixture field failed")
	p.instance = reportFixtureInstance{detailErr: detailErr}
	p.image = reportFixtureImage{nameErr: fieldErr, stateErr: fieldErr, maxErr: fieldErr, usedErr: fieldErr}
	p.extrasErr = extrasErr
	out.Reset()
	err := c.run(args)
	for _, want := range []error{detailErr, extrasErr, fieldErr} {
		if !errors.Is(err, want) {
			t.Errorf("error %v does not wrap %v", err, want)
		}
	}
	for _, field := range []string{"name", "state", "disk capacity", "estimated image storage"} {
		if err == nil || !strings.Contains(err.Error(), "read "+field+" of image image-id") {
			t.Errorf("missing field context for %s in %v", field, err)
		}
	}
	for _, want := range []string{"ID: shell-id", "ID: image-id", "Ownership: self", fixtureDetails, fixtureExtras} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in partial inventory:\n%s", want, out)
		}
	}
}

const reportInstance = `<DescribeInstancesResponse><reservationSet><item><instancesSet><item>
<instanceId>i-%[1]s</instanceId><imageId>ami-shell</imageId><instanceState><name>pending</name></instanceState>
<instanceType>c6a.large</instanceType><ipAddress>192.0.2.10</ipAddress>
<placement><availabilityZone>%[1]sa</availabilityZone></placement>
<tagSet><item><key>spotsh.user</key><value>ec2-user</value></item><item><key>Name</key><value>shell name</value></item></tagSet>
</item></instancesSet></item></reservationSet></DescribeInstancesResponse>`

func TestSpotCLIInventoryOffline(t *testing.T) {
	var enumerations atomic.Int32
	c, out := newSpotReportCLI(t, func(w http.ResponseWriter, r *http.Request, region string) {
		switch action := r.Form.Get("Action"); action {
		case "DescribeRegions":
			enumerations.Add(1)
			fmt.Fprint(w, twoReportRegions)
		case "DescribeInstances":
			fmt.Fprintf(w, reportInstance, region)
		case "DescribeSpotPriceHistory":
			fmt.Fprint(w, "<DescribeSpotPriceHistoryResponse/>")
		case "DescribeKeyPairs":
			fmt.Fprint(w, `<DescribeKeyPairsResponse><keySet><item><keyPairId>key-shell</keyPairId><keyName>shell-key</keyName></item></keySet></DescribeKeyPairsResponse>`)
		case "DescribeVpcs":
			fmt.Fprint(w, `<DescribeVpcsResponse><vpcSet><item><vpcId>vpc-shell</vpcId><isDefault>true</isDefault></item></vpcSet></DescribeVpcsResponse>`)
		case "DescribeSecurityGroups":
			fmt.Fprint(w, "<DescribeSecurityGroupsResponse/>")
		case "DescribeImages":
			fmt.Fprint(w, `<DescribeImagesResponse><imagesSet><item><imageId>ami-shell</imageId><name>shell image</name><imageState>pending</imageState></item></imagesSet></DescribeImagesResponse>`)
		default:
			unexpectedEC2Action(t, w, action)
		}
	})
	for _, tt := range []struct {
		args       string
		want, omit []string
	}{
		{"info", []string{"Region: us-west-2", "ID: i-us-west-2", "Name: shell name", "State: pending", "Public IP: 192.0.2.10"}, []string{"us-east-1", "Keys:", "VPCs:", "Images:"}},
		{"ls --instances=false --keys", []string{"key-shell"}, []string{"Instances:", "VPCs:", "Images:"}},
		{"ls --instances=false --vpcs", []string{"vpc-shell (default)"}, []string{"Instances:", "Keys:", "Images:"}},
		{"--region all ls --all", []string{"ID: i-us-east-1", "ID: i-us-west-2", "Keys:", "VPCs:", "Images:", "ID: ami-shell", "State: creating", "Ownership: self", "Disk capacity: unknown", "Estimated image storage: unknown"}, nil},
	} {
		t.Run(tt.args, func(t *testing.T) {
			out.Reset()
			enumerations.Store(0)
			if err := c.run(strings.Fields(tt.args)); err != nil {
				t.Fatal(err)
			}
			if got := enumerations.Load(); got != 1 {
				t.Fatalf("region enumerations = %d, want 1", got)
			}
			for _, want := range tt.want {
				if !strings.Contains(out.String(), want) {
					t.Errorf("missing %q in inventory:\n%s", want, out)
				}
			}
			for _, omit := range tt.omit {
				if strings.Contains(out.String(), omit) {
					t.Errorf("unexpected %q in inventory:\n%s", omit, out)
				}
			}
		})
	}
}

func TestSpotCLIInventoryPartialOffline(t *testing.T) {
	c, out := newSpotReportCLI(t, func(w http.ResponseWriter, r *http.Request, region string) {
		switch action := r.Form.Get("Action"); action {
		case "DescribeRegions":
			fmt.Fprint(w, twoReportRegions)
		case "DescribeInstances":
			fmt.Fprintf(w, reportInstance, region)
		case "DescribeSpotPriceHistory":
			denyEC2Action(w)
		default:
			unexpectedEC2Action(t, w, action)
		}
	})
	err := c.run([]string{"info"})
	var enrichment *spot.InventoryEnrichmentError
	if !errors.As(err, &enrichment) || !strings.Contains(err.Error(), "us-west-2") ||
		!strings.Contains(out.String(), "ID: i-us-west-2") || !strings.Contains(out.String(), "Public IP: 192.0.2.10") {
		t.Fatalf("inventory = %q, error = %v", out, err)
	}
}

func TestSpotCLIInventoryFailedEnumerationOffline(t *testing.T) {
	c, out := newSpotReportCLI(t, func(w http.ResponseWriter, r *http.Request, _ string) {
		if action := r.Form.Get("Action"); action != "DescribeRegions" {
			unexpectedEC2Action(t, w, action)
			return
		}
		denyEC2Action(w)
	})
	err := c.run(strings.Fields("--region all ls --all"))
	if err == nil || !strings.Contains(err.Error(), "list regions") || out.Len() != 0 {
		t.Fatalf("inventory = %q, error = %v", out, err)
	}
}
