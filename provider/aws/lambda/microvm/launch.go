/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/lambdamicrovms"
	"github.com/aws/aws-sdk-go-v2/service/lambdamicrovms/types"
	"golang.org/x/crypto/ssh"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider"
)

const (
	startupTimeout  = 2 * time.Minute
	rollbackTimeout = 15 * time.Second
)

// Launch starts a MicroVM and registers its identity before confirming startup.
// The selected image determines the guest OS.
func (p *Provider) Launch(ctx context.Context, region provider.RegionID, opts spotsh.InstanceLaunchOptions, args provider.LaunchArgs) (spotsh.Instance, error) {
	var archive string
	if args != nil {
		overrides, ok := args.(*LaunchArgs)
		if !ok {
			return nil, fmt.Errorf("%w, got %T", errLaunchArgsType, args)
		}
		if overrides != nil {
			archive = overrides.ImageArchive
		}
	}

	cfg, err := regionalConfig(ctx, region)
	if err != nil {
		return nil, err
	}
	client := lambdamicrovms.NewFromConfig(cfg)
	image, err := p.selectImage(ctx, cfg, client, opts.ImageID, archive)
	if err != nil {
		return nil, err
	}

	dir, err := regionalDir(region)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	stage, err := os.MkdirTemp(dir, ".launch-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	publicKey, err := writeIdentity(stage)
	if err != nil {
		return nil, err
	}

	vm, err := client.RunMicrovm(ctx, &lambdamicrovms.RunMicrovmInput{
		ImageIdentifier:          aws.String(image.String()),
		RunHookPayload:           &publicKey,
		IngressNetworkConnectors: []string{fmt.Sprintf("arn:%s:lambda:%s:aws:network-connector:aws-network-connector:HTTP_INGRESS", image.Partition, region)},
		IdlePolicy: &types.IdlePolicy{
			AutoResumeEnabled:        aws.Bool(true),
			MaxIdleDurationSeconds:   aws.Int32(900),
			SuspendedDurationSeconds: aws.Int32(1800),
		},
	})
	if err != nil {
		return nil, fmt.Errorf("launch MicroVM in %s: %w", region, err)
	}
	imageID := spotsh.ImageID(aws.ToString(vm.ImageArn))
	if imageID == "" {
		imageID = spotsh.ImageID(image.String())
	}
	inst := newInstance(client, region, spotsh.InstanceID(aws.ToString(vm.MicrovmId)), imageID, vm.State)
	if err := inst.registerLaunch(stage); err != nil {
		return inst, inst.rollbackLaunch(ctx, err)
	}
	if vm.State == types.MicrovmStateTerminating || vm.State == types.MicrovmStateTerminated {
		return inst, inst.startupStateError(vm.StateReason)
	}
	return inst, inst.confirmStartup(ctx)
}

func writeIdentity(dir string) (string, error) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	block, err := ssh.MarshalPrivateKey(key, "spotsh MicroVM")
	if err != nil {
		return "", err
	}
	sshKey, err := ssh.NewPublicKey(pub)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "identity"), pem.EncodeToMemory(block), 0600); err != nil {
		return "", err
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshKey))), nil
}

func (inst *Instance) registerLaunch(stage string) error {
	dir, err := instanceDir(inst.region, inst.id)
	if err != nil {
		return err
	}
	// Rename can replace an empty directory, which may itself be a stored ownership record.
	if _, err := os.Lstat(dir); err == nil {
		return &os.PathError{Op: "register", Path: dir, Err: os.ErrExist}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Rename(stage, dir)
}

func (inst *Instance) rollbackLaunch(ctx context.Context, registrationErr error) error {
	err := fmt.Errorf("register new MicroVM %q in %s: %w", inst.id, inst.region, registrationErr)
	if errors.Is(registrationErr, errInvalidInstanceID) {
		return fmt.Errorf("%w. Check for an unregistered MicroVM in %s because Lambda returned an invalid ID", err, inst.region)
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackTimeout)
	defer cancel()
	if termErr := inst.requestTermination(cleanup); termErr != nil {
		return errors.Join(err, fmt.Errorf("terminate MicroVM %q in %s manually after rollback failed: %w", inst.id, inst.region, termErr))
	}
	return fmt.Errorf("termination accepted after registration failed: %w", err)
}

func (inst *Instance) confirmStartup(ctx context.Context) error {
	startup, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()
	vm, err := waitForStartup(startup, inst.client, inst.id)
	if err != nil {
		return fmt.Errorf("confirm startup of MicroVM %q in %s: %w", inst.id, inst.region, err)
	}
	inst.state = vm.State
	if image := aws.ToString(vm.ImageArn); image != "" {
		inst.imageID = spotsh.ImageID(image)
	}
	switch vm.State {
	case types.MicrovmStateRunning, types.MicrovmStateSuspending, types.MicrovmStateSuspended:
		return nil
	default:
		return inst.startupStateError(vm.StateReason)
	}
}

// A new MicroVM may be missing from GetMicrovm or still pending while its run hook starts.
func waitForStartup(ctx context.Context, client *lambdamicrovms.Client, id spotsh.InstanceID) (*lambdamicrovms.GetMicrovmOutput, error) {
	for {
		vm, err := getMicrovm(ctx, client, id)
		if err == nil && vm.State != types.MicrovmStatePending {
			return vm, nil
		}
		if err != nil && !apiErrorIs(err, "ResourceNotFoundException") {
			return nil, err
		}
		if err := waitInterval(ctx, time.Second); err != nil {
			return nil, err
		}
	}
}

func (inst *Instance) startupStateError(reason *string) error {
	if detail := aws.ToString(reason); detail != "" {
		return fmt.Errorf("MicroVM %q in %s reached state %q during startup: %s", inst.id, inst.region, inst.state, detail)
	}
	return fmt.Errorf("MicroVM %q in %s reached state %q during startup", inst.id, inst.region, inst.state)
}
