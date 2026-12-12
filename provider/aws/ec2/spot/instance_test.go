/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/smithy-go"

	"github.com/mikeb26/spotsh"
)

const (
	instanceTestPending = `<item><instanceId>i-pending</instanceId><imageId>ami-source</imageId>
		<instanceState><name>pending</name></instanceState><tagSet><item><key>spotsh.user</key><value>ec2-user</value></item></tagSet></item>`
	instanceTestStopped = `<item><instanceId>i-paused</instanceId><imageId>ami-source</imageId>
		<instanceState><name>stopped</name></instanceState><tagSet><item><key>spotsh.user</key><value>ec2-user</value></item>
		<item><key>Name</key><value>work shell</value></item></tagSet></item>`
	instanceTestUnmanaged = `<item><instanceId>i-unmanaged</instanceId><instanceState><name>running</name></instanceState>
		<tagSet><item><key>other.user</key><value>ec2-user</value></item></tagSet></item>`
	instanceTestMissingID = `<item><tagSet><item><key>spotsh.user</key><value>ec2-user</value></item></tagSet></item>`
)

func writeInstanceTestPage(w http.ResponseWriter, instances, nextToken string) {
	fmt.Fprintf(w, `<DescribeInstancesResponse><reservationSet><item><instancesSet>%s</instancesSet></item></reservationSet>`, instances)
	if nextToken != "" {
		fmt.Fprintf(w, `<nextToken>%s</nextToken>`, nextToken)
	}
	fmt.Fprint(w, `</DescribeInstancesResponse>`)
}

func TestSpotInstanceDiscoveryOffline(t *testing.T) {
	var amiAvailable atomic.Bool
	amiAvailable.Store(true)
	var mu sync.Mutex
	var calls []string
	spotTestAWS(t, spotTestEast, func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Authorization"), "/us-west-2/ec2/") {
			t.Error("expected the explicitly selected us-west-2 region")
		}
		action := r.Form.Get("Action")
		mu.Lock()
		calls = append(calls, action)
		mu.Unlock()
		switch action {
		case "DescribeImages":
			if !amiAvailable.Load() {
				t.Error("discovery queried a deregistered source AMI")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			fmt.Fprint(w, `<DescribeImagesResponse><imagesSet><item><imageId>ami-source</imageId></item></imagesSet></DescribeImagesResponse>`)
		case "DescribeInstances":
			if r.Form.Get("Filter.1.Name") != "tag-key" || r.Form.Get("Filter.1.Value.1") != "spotsh.user" {
				t.Errorf("ownership filter = %v, want spotsh.user", r.Form)
			}
			id := r.Form.Get("Filter.2.Value.1")
			if id != "" && (r.Form.Get("Filter.2.Name") != "instance-id" || r.Form.Get("InstanceId.1") != "") {
				t.Errorf("expected exact instance-id filter, got %v", r.Form)
			}
			switch {
			case id == "i-unmanaged":
				writeInstanceTestPage(w, instanceTestUnmanaged, "")
			case id != "" && id != "i-paused":
				t.Errorf("unexpected instance ID %q", id)
				w.WriteHeader(http.StatusBadRequest)
			case r.Form.Get("NextToken") == "page2":
				writeInstanceTestPage(w, instanceTestStopped, "")
			case r.Form.Get("NextToken") == "":
				writeInstanceTestPage(w, instanceTestPending+instanceTestUnmanaged, "page2")
			default:
				t.Errorf("unexpected page token in %v", r.Form)
				w.WriteHeader(http.StatusBadRequest)
			}
		default:
			t.Errorf("unexpected AWS operation %q", action)
			w.WriteHeader(http.StatusBadRequest)
		}
	})

	ctx := t.Context()
	p := New()
	if image, err := p.LookupImage(ctx, spotTestWest, "ami-source"); err != nil || image == nil || image.ID() != "ami-source" {
		t.Fatalf("fixture source image = %v, %v", image, err)
	}
	amiAvailable.Store(false)
	mu.Lock()
	calls = nil
	mu.Unlock()

	instances, err := p.listInstances(ctx, spotTestWest)
	if err != nil || len(instances) != 2 || instances[0].ID() != "i-pending" || instances[1].ID() != "i-paused" {
		t.Fatalf("managed instances = %v, %v, want i-pending and i-paused", instances, err)
	}
	if id := instances[0].SourceImageID(); id != "ami-source" {
		t.Errorf("pending instance source ID = %q, want ami-source", id)
	}
	if name, err := instances[0].Name(); name != "" || err != nil {
		t.Errorf("omitted Name = %q, %v, want empty name and nil error", name, err)
	}
	if state, err := instances[0].State(); state != spotsh.InstanceStatePending || err != nil {
		t.Errorf("pending State = %q, %v", state, err)
	}
	if state, err := instances[1].State(); state != spotsh.InstanceStateStopped || err != nil {
		t.Errorf("listed instance State = %q, %v, want stopped", state, err)
	}
	inst, err := p.lookupInstance(ctx, spotTestWest, "i-paused")
	if err != nil || inst == nil || inst.ID() != "i-paused" || inst.SourceImageID() != "ami-source" {
		t.Fatalf("exact lookup = %v, %v, want i-paused with source ami-source", inst, err)
	}
	if name, err := inst.Name(); name != "work shell" || err != nil {
		t.Errorf("Name = %q, %v, want work shell", name, err)
	}
	if state, err := inst.State(); state != spotsh.InstanceStateStopped || err != nil {
		t.Errorf("looked-up instance State = %q, %v, want stopped", state, err)
	}
	if inst, err := p.lookupInstance(ctx, spotTestWest, "i-unmanaged"); inst != nil || !errors.Is(err, errInstanceNotFound) {
		t.Errorf("untagged exact lookup = %v, %v, want managed instance not found", inst, err)
	}
	if inst, err := p.lookupInstance(ctx, spotTestWest, ""); inst != nil || !errors.Is(err, errMissingInstanceID) {
		t.Errorf("empty instance lookup = %v, %v, want %v", inst, err, errMissingInstanceID)
	}
	if dest, err := (&instance{}).PrepareSSH(ctx); !errors.Is(err, errMissingInstanceID) {
		t.Errorf("empty instance SSH destination = %v, %v, want %v", dest, err, errMissingInstanceID)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{"DescribeInstances", "DescribeInstances", "DescribeInstances", "DescribeInstances", "DescribeInstances"}
	if !slices.Equal(calls, want) {
		t.Errorf("discovery AWS operations = %v, want %v", calls, want)
	}
}

func TestSpotInstanceIncompleteOffline(t *testing.T) {
	for _, test := range []struct {
		name      string
		instances string
		nextToken string
		err       string
	}{
		{name: "denied page", err: "UnauthorizedOperation"},
		{name: "missing ID", instances: instanceTestMissingID, err: "without an ID"},
		{name: "repeated token", nextToken: "page2", err: "repeated a pagination token"},
	} {
		t.Run(test.name, func(t *testing.T) {
			spotTestAWS(t, spotTestEast, func(w http.ResponseWriter, r *http.Request) {
				if r.Form.Get("Action") != "DescribeInstances" {
					t.Errorf("unexpected AWS operation %q", r.Form.Get("Action"))
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if r.Form.Get("NextToken") == "" {
					writeInstanceTestPage(w, instanceTestPending, "page2")
					return
				}
				if test.name == "denied page" {
					w.WriteHeader(http.StatusForbidden)
					fmt.Fprint(w, `<Response><Errors><Error><Code>UnauthorizedOperation</Code><Message>access denied</Message></Error></Errors></Response>`)
					return
				}
				writeInstanceTestPage(w, test.instances, test.nextToken)
			})
			instances, err := New().listInstances(t.Context(), spotTestWest)
			if instances != nil || err == nil || !strings.Contains(err.Error(), string(spotTestWest)) {
				t.Fatalf("incomplete discovery = %v, %v, want regional error and no partial inventory", instances, err)
			}
			if test.name == "denied page" {
				var apiErr smithy.APIError
				if !errors.As(err, &apiErr) || apiErr.ErrorCode() != test.err {
					t.Errorf("failed page error = %v, want %s", err, test.err)
				}
			} else if !strings.Contains(err.Error(), test.err) {
				t.Errorf("incomplete instance error = %v, want %s", err, test.err)
			}
		})
	}
}

func TestSpotInstanceStateOffline(t *testing.T) {
	for _, test := range []struct {
		state *types.InstanceState
		want  spotsh.InstanceState
	}{
		{nil, spotsh.InstanceStateUnknown},
		{&types.InstanceState{Name: "future-state"}, spotsh.InstanceStateUnknown},
		{&types.InstanceState{Name: types.InstanceStateNamePending}, spotsh.InstanceStatePending},
		{&types.InstanceState{Name: types.InstanceStateNameRunning}, spotsh.InstanceStateRunning},
		{&types.InstanceState{Name: types.InstanceStateNameStopping}, spotsh.InstanceStateStopping},
		{&types.InstanceState{Name: types.InstanceStateNameStopped}, spotsh.InstanceStateStopped},
		{&types.InstanceState{Name: types.InstanceStateNameShuttingDown}, spotsh.InstanceStateTerminating},
		{&types.InstanceState{Name: types.InstanceStateNameTerminated}, spotsh.InstanceStateTerminated},
	} {
		inst := instance{description: types.Instance{State: test.state}}
		if got, err := inst.State(); got != test.want || err != nil {
			t.Errorf("State for %v = %q, %v, want %q", test.state, got, err, test.want)
		}
	}
}
