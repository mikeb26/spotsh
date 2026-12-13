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
	"sync/atomic"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/smithy-go"

	"github.com/mikeb26/spotsh"
)

func TestSpotImagesOffline(t *testing.T) {
	const images = `<DescribeImagesResponse><imagesSet><item>
		<imageId>ami-example</imageId><imageOwnerId>000000000001</imageOwnerId><name>example</name><rootDeviceName>/dev/xvda</rootDeviceName>
		<blockDeviceMapping><item><deviceName>/dev/xvda</deviceName><ebs><volumeSize>8</volumeSize><snapshotId>snap-example</snapshotId></ebs></item></blockDeviceMapping>
	</item></imagesSet></DescribeImagesResponse>`
	var snapshotCalls atomic.Int32
	spotTestAWS(t, spotTestEast, func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if !strings.Contains(auth, "Credential=spot-test-key/") || !strings.Contains(auth, "/us-west-2/ec2/") {
			t.Error("expected fake credentials signed for us-west-2")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch r.Form.Get("Action") {
		case "DescribeImages":
			fmt.Fprint(w, images)
		case "DescribeSnapshots":
			if r.Form.Get("Owner.1") != "self" || r.Form.Get("Filter.1.Name") != "snapshot-id" || r.Form.Get("Filter.1.Value.1") != "snap-example" {
				t.Errorf("expected the self-owned backing snapshot query, got %v", r.Form)
			}
			if snapshotCalls.Add(1) > 1 {
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, `<Response><Errors><Error><Code>UnauthorizedOperation</Code><Message>snapshot access denied</Message></Error></Errors></Response>`)
				return
			}
			fmt.Fprint(w, `<DescribeSnapshotsResponse><snapshotSet><item><snapshotId>snap-example</snapshotId><fullSnapshotSizeInBytes>629145600</fullSnapshotSizeInBytes></item></snapshotSet></DescribeSnapshotsResponse>`)
		case "DescribeLaunchTemplates":
			fmt.Fprint(w, `<DescribeLaunchTemplatesResponse/>`)
		case "DescribeKeyPairs":
			fmt.Fprint(w, `<DescribeKeyPairsResponse/>`)
		case "CreateLaunchTemplate":
			if id := r.Form.Get("LaunchTemplateData.ImageId"); id != "ami-example" {
				t.Errorf("launch template AMI = %q, want ami-example", id)
			}
			if size := r.Form.Get("LaunchTemplateData.BlockDeviceMapping.1.Ebs.VolumeSize"); size != "64" {
				t.Errorf("launch template root volume size = %q, want 64 GiB", size)
			}
			fmt.Fprint(w, `<CreateLaunchTemplateResponse><launchTemplate><launchTemplateId>lt-example</launchTemplateId></launchTemplate></CreateLaunchTemplateResponse>`)
		default:
			t.Errorf("unexpected AWS action %q", r.Form.Get("Action"))
			w.WriteHeader(http.StatusBadRequest)
		}
	})

	ctx := context.Background()
	p := New()
	listed, err := p.ListImages(ctx, spotTestWest)
	if err != nil || len(listed) != 1 || listed[0].ID() != "ami-example" {
		t.Fatalf("ListImages() = %v, %v, want ami-example", listed, err)
	}
	image, err := p.LookupImage(ctx, spotTestWest, "ami-example")
	if err != nil || image == nil || image.ID() != "ami-example" {
		t.Fatalf("LookupImage() = %v, %v, want ami-example", image, err)
	}
	if used, err := image.UsedCapacity(); used != 0 {
		t.Errorf("lookup UsedCapacity() = %d, %v, want 0 and a permission error", used, err)
	} else {
		var apiErr smithy.APIError
		if !errors.As(err, &apiErr) || apiErr.ErrorCode() != "UnauthorizedOperation" {
			t.Errorf("lookup UsedCapacity() error = %v, want UnauthorizedOperation", err)
		}
	}

	// The existing launch path enlarges the root volume independently of the AMI.
	cfg, err := regionalConfig(ctx, spotTestWest)
	if err != nil {
		t.Fatal(err)
	}
	launchArgs := &LaunchEc2SpotArgs{
		AmiName: "example", KeyPair: "test-key", SecurityGroupId: "sg-example", User: "ec2-user", RootVolSizeInGiB: 64,
	}
	client := ec2.NewFromConfig(cfg)
	var result LaunchEc2SpotResult
	rootDevice, err := prepareLaunchImage(ctx, cfg, client, launchArgs, &result, legacyLaunch)
	if err != nil {
		t.Fatal(err)
	}
	if id, err := createLaunchTemplate(ctx, cfg, client, launchArgs, launchArgs.KeyPair, rootDevice, &result); id != "lt-example" || err != nil {
		t.Fatalf("createLaunchTemplate() = %q, %v, want lt-example", id, err)
	}
	for _, result := range []spotsh.Image{listed[0], image} {
		if max, err := result.MaxCapacity(); max != 8<<30 || err != nil {
			t.Errorf("MaxCapacity() = %d, %v, want 8 GiB, nil", max, err)
		}
	}
	if used, err := listed[0].UsedCapacity(); used != 600<<20 || err != nil {
		t.Errorf("listed UsedCapacity() = %d, %v, want 600 MiB, nil", used, err)
	}
	if calls := snapshotCalls.Load(); calls != 2 {
		t.Errorf("DescribeSnapshots called %d times, want only list and lookup", calls)
	}
}
