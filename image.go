/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spotsh

import "context"

// ImageID is a provider's opaque identifier for an image.
type ImageID string

// ImageState is the provider-independent lifecycle state of an image.
// Its zero value means the state is unknown.
type ImageState string

const (
	ImageStateUnknown  ImageState = ""
	ImageStateCreating ImageState = "creating"
	ImageStateReady    ImageState = "ready"
	ImageStateFailed   ImageState = "failed"
	ImageStateDeleting ImageState = "deleting"
	ImageStateDeleted  ImageState = "deleted"
)

// ImageOwner is the owner of an image. it could be the provider itself, the
// user, or a third party account
type ImageOwner string

const (
	ImageOwnerUnknown    ImageOwner = ""
	ImageOwnerProvider   ImageOwner = "provider"
	ImageOwnerSelf       ImageOwner = "self"
	ImageOwnerThirdParty ImageOwner = "third-party"
)

// Image is a persistent copy of a shell environment's disk from which a
// provider can launch instances.
//
// If the provider omits a name, state, or capacity, its accessor returns the
// zero value and a nil error. If reading the field fails, it returns the error.
type Image interface {
	ID() ImageID

	Owner() ImageOwner

	// Name returns the human-readable name used in image listings.
	Name() (string, error)

	// State returns the last observed lifecycle state.
	State() (ImageState, error)

	// MaxCapacity returns the logical disk capacity in bytes before any
	// launch-time overrides. A result of (0, nil) means the capacity is unknown.
	MaxCapacity() (uint64, error)

	// UsedCapacity estimates the storage billed to retain the image, in bytes.
	// It can exceed MaxCapacity when the image includes saved memory.
	// A result of (0, nil) means the estimate is unknown.
	UsedCapacity() (uint64, error)

	// Destroy deletes the image. If deletion is unsupported, it returns an
	// error wrapping errors.ErrUnsupported.
	Destroy(ctx context.Context) error
}
