/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/lambdamicrovms"
	"github.com/aws/aws-sdk-go-v2/service/lambdamicrovms/types"

	"github.com/mikeb26/spotsh"
)

// Suspend requests suspension of the managed instance.
func (inst *Instance) Suspend(ctx context.Context) error {
	if _, err := managedInstanceDir(inst.region, inst.id); err != nil {
		return err
	}
	_, err := inst.client.SuspendMicrovm(ctx, &lambdamicrovms.SuspendMicrovmInput{
		MicrovmIdentifier: aws.String(string(inst.id)),
	})
	return inst.reconcileLifecycle(ctx, "suspend", err, types.MicrovmStateSuspending, types.MicrovmStateSuspended)
}

// Resume requests resumption of the managed instance with its existing identity.
func (inst *Instance) Resume(ctx context.Context) error {
	if _, err := managedInstanceDir(inst.region, inst.id); err != nil {
		return err
	}
	_, err := inst.client.ResumeMicrovm(ctx, &lambdamicrovms.ResumeMicrovmInput{
		MicrovmIdentifier: aws.String(string(inst.id)),
	})
	return inst.reconcileLifecycle(ctx, "resume", err, types.MicrovmStatePending, types.MicrovmStateRunning)
}

// Terminate requests permanent termination and removes the local record once
// the service accepts the request or confirms termination is underway.
func (inst *Instance) Terminate(ctx context.Context) error {
	dir, err := managedInstanceDir(inst.region, inst.id)
	if err != nil {
		return err
	}
	if err := inst.requestTermination(ctx); err != nil {
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("remove MicroVM %q record in %s after termination was accepted: %w", inst.id, inst.region, err)
	}
	return nil
}

func (inst *Instance) requestTermination(ctx context.Context) error {
	_, err := inst.client.TerminateMicrovm(ctx, &lambdamicrovms.TerminateMicrovmInput{
		MicrovmIdentifier: aws.String(string(inst.id)),
	})
	return inst.reconcileLifecycle(ctx, "terminate", err, types.MicrovmStateTerminating, types.MicrovmStateTerminated)
}

func (inst *Instance) reconcileLifecycle(ctx context.Context, action string, err error, accepted ...types.MicrovmState) error {
	if err == nil {
		return nil
	}
	actionErr := fmt.Errorf("%s MicroVM %q in %s: %w", action, inst.id, inst.region, err)
	if !apiErrorIs(err, "ConflictException") {
		return actionErr
	}
	vm, checkErr := getMicrovm(ctx, inst.client, inst.id)
	if checkErr != nil {
		return errors.Join(actionErr, checkErr)
	}
	if slices.Contains(accepted, vm.State) {
		return nil
	}
	return actionErr
}

// CreateImage reports that MicroVM disk capture is unsupported.
func (inst *Instance) CreateImage(context.Context, string, string) (spotsh.Image, error) {
	return nil, fmt.Errorf("capture disk image of MicroVM %q: %w", inst.id, errors.ErrUnsupported)
}
