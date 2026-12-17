/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/service/lambdamicrovms"
	"github.com/aws/aws-sdk-go-v2/service/lambdamicrovms/types"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider"
)

// Instance holds a managed MicroVM and its last observed metadata.
type Instance struct {
	client  *lambdamicrovms.Client
	region  provider.RegionID
	id      spotsh.InstanceID
	imageID spotsh.ImageID
	state   types.MicrovmState
}

func newInstance(client *lambdamicrovms.Client, region provider.RegionID, id spotsh.InstanceID, imageID spotsh.ImageID, state types.MicrovmState) *Instance {
	return &Instance{client: client, region: region, id: id, imageID: imageID, state: state}
}

func (inst *Instance) ID() spotsh.InstanceID         { return inst.id }
func (inst *Instance) SourceImageID() spotsh.ImageID { return inst.imageID }
func (*Instance) Name() (string, error)              { return "", nil }

// PrepareUDP reports that the SSH bridge cannot forward UDP traffic.
func (inst *Instance) PrepareUDP(_ context.Context, port uint16) (string, error) {
	return "", fmt.Errorf("UDP port %d on MicroVM %q: %w", port, inst.id, errors.ErrUnsupported)
}

func (inst *Instance) State() (spotsh.InstanceState, error) {
	switch inst.state {
	case types.MicrovmStatePending:
		return spotsh.InstanceStatePending, nil
	case types.MicrovmStateRunning:
		return spotsh.InstanceStateRunning, nil
	case types.MicrovmStateSuspending:
		return spotsh.InstanceStateSuspending, nil
	case types.MicrovmStateSuspended:
		return spotsh.InstanceStateSuspended, nil
	case types.MicrovmStateTerminating:
		return spotsh.InstanceStateTerminating, nil
	case types.MicrovmStateTerminated:
		return spotsh.InstanceStateTerminated, nil
	default:
		return spotsh.InstanceStateUnknown, nil
	}
}
