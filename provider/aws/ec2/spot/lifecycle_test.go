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
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/mikeb26/spotsh"
	providerec2 "github.com/mikeb26/spotsh/provider/aws/ec2"
)

const captureTestSource = `<item><instanceId>i-paused</instanceId><tagSet>
	<item><key>spotsh.user</key><value>ec2-user</value></item>
	<item><key>spotsh.os</key><value>amzn2023</value></item>
	<item><key>spotsh.vpn</key><value>true</value></item>
	<item><key>Name</key><value>work shell</value></item>
</tagSet></item>`

func TestSpotInstanceTerminateOffline(t *testing.T) {
	var descriptions, terminations atomic.Int32
	spotTestAWS(t, spotTestEast, func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Authorization"), "/us-west-2/ec2/") {
			t.Error("expected the instance's us-west-2 region")
		}
		switch r.Form.Get("Action") {
		case "DescribeInstances":
			descriptions.Add(1)
			writeInstanceTestPage(w, captureTestSource, "")
		case "TerminateInstances":
			terminations.Add(1)
			if ids := r.Form["InstanceId.1"]; len(ids) != 1 || ids[0] != "i-paused" || r.Form.Has("InstanceId.2") || r.Form.Get("DryRun") != "false" {
				t.Errorf("unexpected termination parameters %v", r.Form)
			}
			fmt.Fprint(w, `<TerminateInstancesResponse/>`)
		default:
			t.Errorf("unexpected EC2 request %v", r.Form)
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	ctx := t.Context()
	instances, err := New().ListInstances(ctx, spotTestWest)
	if err != nil || len(instances) != 1 || instances[0].ID() != "i-paused" {
		t.Fatalf("ListInstances() = %v, %v, want i-paused", instances, err)
	}
	inst := instances[0]
	if err := inst.Suspend(ctx); !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("Suspend() = %v, want ErrUnsupported", err)
	}
	if err := inst.Resume(ctx); !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("Resume() = %v, want ErrUnsupported", err)
	}
	if got := terminations.Load(); got != 0 {
		t.Errorf("unsupported operations issued %d terminations", got)
	}
	if err := inst.Terminate(ctx); err != nil {
		t.Fatal(err)
	}
	cfg, err := regionalConfig(ctx, spotTestWest)
	if err != nil {
		t.Fatal(err)
	}
	if err := TerminateInstance(cfg, "i-paused"); err != nil {
		t.Fatalf("legacy TerminateInstance() = %v", err)
	}
	if got := terminations.Load(); got != 2 {
		t.Errorf("termination request count = %d, want 2", got)
	}
	if got := descriptions.Load(); got != 1 {
		t.Errorf("instance description request count = %d, want one discovery request", got)
	}
}

func TestSpotInstanceTerminateCancellationOffline(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	spotTestAWS(t, spotTestEast, func(w http.ResponseWriter, r *http.Request) {
		if r.Form.Get("Action") != "TerminateInstances" {
			t.Errorf("unexpected EC2 request %v", r.Form)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		cancel()
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
			t.Error("EC2 termination request was not canceled")
		}
	})
	cfg, err := regionalConfig(ctx, spotTestWest)
	if err != nil {
		t.Fatal(err)
	}
	inst := &instance{cfg: cfg, description: types.Instance{InstanceId: aws.String("i-paused")}}
	if err := inst.Terminate(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("Terminate() = %v, want context cancellation", err)
	}
}

func TestSpotInstanceCaptureOffline(t *testing.T) {
	spotTestAWS(t, spotTestEast, func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Authorization"), "/us-west-2/ec2/") {
			t.Error("expected the source instance's us-west-2 region")
		}
		switch r.Form.Get("Action") {
		case "DescribeInstances":
			if r.Form.Get("Filter.2.Value.1") == "i-paused" {
				writeInstanceTestPage(w, instanceTestStopped, "")
				return
			}
			if r.Form.Get("InstanceId.1") != "i-paused" {
				t.Errorf("expected an exact request for the source instance, got %v", r.Form)
			}
			writeInstanceTestPage(w, captureTestSource, "")
		case "CreateImage":
			for key, want := range map[string]string{
				"InstanceId":                      "i-paused",
				"TagSpecification.1.ResourceType": "image",
				"TagSpecification.1.Tag.1.Key":    "spotsh.user",
				"TagSpecification.1.Tag.1.Value":  "ec2-user",
				"TagSpecification.1.Tag.2.Key":    "spotsh.os",
				"TagSpecification.1.Tag.2.Value":  "amzn2023",
			} {
				if got := r.Form.Get(key); got != want {
					t.Errorf("CreateImage %s = %q, want %q", key, got, want)
				}
			}
			if r.Form.Has("TagSpecification.1.Tag.3.Key") || r.Form.Has("TagSpecification.2.ResourceType") {
				t.Error("CreateImage included extra tags or applied them to another resource")
			}
			switch r.Form.Get("Name") {
			case "capture":
				if r.Form.Has("Description") {
					t.Error("CreateImage sent an omitted description")
				}
			case "capture-legacy":
				if got := r.Form.Get("Description"); got != "saved shell" {
					t.Errorf("legacy CreateImage description = %q, want saved shell", got)
				}
			case "capture-missing-id":
				fmt.Fprint(w, `<CreateImageResponse/>`)
				return
			default:
				t.Errorf("unexpected AMI name %q", r.Form.Get("Name"))
			}
			fmt.Fprint(w, `<CreateImageResponse><imageId>ami-captured</imageId></CreateImageResponse>`)
		default:
			t.Errorf("unexpected EC2 request %v", r.Form)
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	ctx := t.Context()
	inst, err := New().LookupInstance(ctx, spotTestWest, "i-paused")
	if err != nil {
		t.Fatal(err)
	}
	image, err := inst.CreateImage(ctx, "capture", "")
	if err != nil || image == nil || image.ID() != "ami-captured" || image.Owner() != spotsh.ImageOwnerSelf {
		t.Fatalf("CreateImage() = %v, %v, want self-owned ami-captured", image, err)
	}
	if name, err := image.Name(); name != "capture" || err != nil {
		t.Errorf("Name() = %q, %v, want capture", name, err)
	}
	if state, err := image.State(); state != spotsh.ImageStateCreating || err != nil {
		t.Errorf("State() = %q, %v, want creating", state, err)
	}
	if max, err := image.MaxCapacity(); max != 0 || err != nil {
		t.Errorf("MaxCapacity() = %d, %v, want omitted capacity", max, err)
	}
	if used, err := image.UsedCapacity(); used != 0 || err != nil {
		t.Errorf("UsedCapacity() = %d, %v, want omitted capacity", used, err)
	}
	if image, err := inst.CreateImage(ctx, "capture-missing-id", ""); image != nil || err == nil || !strings.Contains(err.Error(), "no ID") {
		t.Errorf("CreateImage() with missing ID = %v, %v, want an error and nil image", image, err)
	}
	cfg, err := regionalConfig(ctx, spotTestWest)
	if err != nil {
		t.Fatal(err)
	}
	if id, err := providerec2.CreateImage(cfg, "i-paused", "capture-legacy", "saved shell"); id != "ami-captured" || err != nil {
		t.Errorf("legacy CreateImage() = %q, %v, want ami-captured", id, err)
	}
}

func TestSpotInstanceCaptureCancellationOffline(t *testing.T) {
	for _, canceledAction := range []string{"DescribeInstances", "CreateImage"} {
		t.Run(canceledAction, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			spotTestAWS(t, spotTestEast, func(w http.ResponseWriter, r *http.Request) {
				action := r.Form.Get("Action")
				switch {
				case action == canceledAction:
					cancel()
					select {
					case <-r.Context().Done():
					case <-time.After(2 * time.Second):
						t.Errorf("%s request was not canceled", action)
					}
				case action == "DescribeInstances":
					writeInstanceTestPage(w, captureTestSource, "")
				default:
					t.Errorf("unexpected EC2 request %v", r.Form)
					w.WriteHeader(http.StatusBadRequest)
				}
			})
			cfg, err := regionalConfig(ctx, spotTestWest)
			if err != nil {
				t.Fatal(err)
			}
			inst := &instance{cfg: cfg, description: types.Instance{InstanceId: aws.String("i-paused")}}
			if image, err := inst.CreateImage(ctx, "capture", ""); image != nil || !errors.Is(err, context.Canceled) {
				t.Errorf("CreateImage() = %v, %v, want context cancellation and nil image", image, err)
			}
		})
	}
}
