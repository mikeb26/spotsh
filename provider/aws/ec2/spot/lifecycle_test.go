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
)

func TestSpotInstanceTerminateOffline(t *testing.T) {
	var terminations atomic.Int32
	spotTestAWS(t, spotTestEast, func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Authorization"), "/us-west-2/ec2/") {
			t.Error("expected the instance's us-west-2 region")
		}
		switch r.Form.Get("Action") {
		case "DescribeInstances":
			writeInstanceTestPage(w, instanceTestStopped, "")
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
	inst, err := New().lookupInstance(ctx, spotTestWest, "i-paused")
	if err != nil {
		t.Fatal(err)
	}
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
