/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spotsh

import (
	"context"

	"github.com/mikeb26/spotsh/ssh"
)

// InstanceID is a provider's opaque identifier for an instance.
type InstanceID string

// InstanceState is the provider-independent lifecycle state of an instance.
// Its zero value means the state is unknown.
//
// Suspending and suspended are reserved for instances whose provider supports
// resuming them with the same ID. Suspending indicates a transition to that
// resumable state. The provider's SSH preparation waits for suspension and
// resumes the instance when needed.
//
// Only pending, running, suspending and suspended qualify for automatic reuse.
// Selection checks every state after discovery and aborts if a state read fails.
type InstanceState string

const (
	InstanceStateUnknown     InstanceState = ""
	InstanceStatePending     InstanceState = "pending"
	InstanceStateRunning     InstanceState = "running"
	InstanceStateSuspending  InstanceState = "suspending"
	InstanceStateSuspended   InstanceState = "suspended"
	InstanceStateStopping    InstanceState = "stopping"
	InstanceStateStopped     InstanceState = "stopped"
	InstanceStateTerminating InstanceState = "terminating"
	InstanceStateTerminated  InstanceState = "terminated"
)

// InstanceLaunchOptions selects the source image for a new instance.
type InstanceLaunchOptions struct {
	// ImageID identifies the source image. If empty, the provider uses its
	// configured image or selects a default using OS where supported.
	ImageID ImageID

	// OS is the preferred operating system for default image selection
	// on providers that support it.
	OS OperatingSystem
}

// Instance is a shell environment launched by a provider. Its ID stays the
// same across suspend and resume. An unsupported operation returns an error
// wrapping errors.ErrUnsupported.
//
// Name and State return a zero value and a nil error when the provider omits
// the field. If reading the field fails, the method returns the error.
type Instance interface {
	ID() InstanceID

	// SourceImageID identifies the image used at launch, even after its deletion.
	SourceImageID() ImageID

	// Name returns the instance's human-readable name.
	Name() (string, error)

	// State returns the lifecycle state observed at launch or lookup.
	State() (InstanceState, error)

	// Details returns additional human-readable information about the instance,
	// or an empty string and nil if there is nothing to add.
	Details(ctx context.Context) (string, error)

	// PrepareSSH prepares the destination used by ssh and scp to reach the shell.
	PrepareSSH(ctx context.Context) (ssh.Destination, error)

	// PrepareUDP allows UDP traffic from the caller to port and returns a
	// publicly reachable host:port endpoint.
	PrepareUDP(ctx context.Context, port uint16) (string, error)

	// Suspend pauses the instance so it can be resumed later.
	Suspend(ctx context.Context) error

	// Resume brings a suspended instance back into use.
	Resume(ctx context.Context) error

	// Terminate permanently ends the instance.
	Terminate(ctx context.Context) error

	// CreateImage captures the instance's disk contents under the given name.
	// The description is optional.
	CreateImage(ctx context.Context, name, description string) (Image, error)
}
