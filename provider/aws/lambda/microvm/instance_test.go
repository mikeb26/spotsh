/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/lambdamicrovms/types"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider"
)

func TestMicroVMUnsupportedOperationsOffline(t *testing.T) {
	ctx := t.Context()
	inst := newInstance(nil, testRegion, "mvm-test", "", types.MicrovmStateRunning)
	if endpoint, err := inst.PrepareUDP(ctx, 1234); endpoint != "" || !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("PrepareUDP() = %q, %v", endpoint, err)
	}
	p := New()
	regions := []provider.RegionID{testRegion}
	opts := provider.PriceOptions{CSV: true}
	if report, err := p.Prices(ctx, regions, opts, nil); report != "" || !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("Prices(nil) = %q, %v", report, err)
	}
	if report, err := p.Prices(ctx, regions, opts, foreignListArgs{}); report != "" || !errors.Is(err, errPriceArgsType) {
		t.Errorf("Prices(foreign args) = %q, %v", report, err)
	}
}

func TestMicroVMInstanceStateOffline(t *testing.T) {
	type stateCase struct {
		service types.MicrovmState
		want    spotsh.InstanceState
	}
	for _, tc := range []stateCase{
		{types.MicrovmStatePending, spotsh.InstanceStatePending},
		{types.MicrovmStateRunning, spotsh.InstanceStateRunning},
		{types.MicrovmStateSuspending, spotsh.InstanceStateSuspending},
		{types.MicrovmStateSuspended, spotsh.InstanceStateSuspended},
		{types.MicrovmStateTerminating, spotsh.InstanceStateTerminating},
		{types.MicrovmStateTerminated, spotsh.InstanceStateTerminated},
		{"", spotsh.InstanceStateUnknown},
		{"UNRECOGNIZED", spotsh.InstanceStateUnknown},
	} {
		inst := newInstance(nil, testRegion, "mvm-test", "", tc.service)
		if state, err := inst.State(); state != tc.want || err != nil {
			t.Errorf("State() for %q = %q, %v, want %q, nil", tc.service, state, err, tc.want)
		}
	}
}
