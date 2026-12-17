/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import "errors"

var (
	errNoRegion               = errors.New("no Lambda MicroVM region configured")
	errAllRegions             = errors.New("expected a single Lambda MicroVM region, got \"all\"")
	errMissingImageDockerfile = errors.New("image archive must contain a Dockerfile at its root")
	errInvalidImageDockerfile = errors.New("image archive Dockerfile must be a single regular file")
	errInvalidCallerIdentity  = errors.New("STS returned an invalid caller identity")
	errInvalidBucket          = errors.New("enter an S3 bucket name")
	errInvalidBuildRole       = errors.New("enter an IAM build role ARN in the selected account")
	errMissingBucketRegion    = errors.New("S3 did not return the artifact bucket region")
	errUnmanagedBuildRole     = errors.New("the reserved build role name is in use by an unmanaged role")
	errInvalidImageARN        = errors.New("specify an SSH-ready MicroVM image ARN")
	errInvalidListedImage     = errors.New("Lambda returned an invalid account image ARN")
	errRepeatedImageToken     = errors.New("Lambda repeated an image pagination token")
	errMismatchedImageARN     = errors.New("Lambda returned a different MicroVM image")
	errNoActiveImageVersion   = errors.New("MicroVM image has no active version")
	errMismatchedImageVersion = errors.New("Lambda returned a different MicroVM image or version")
	errMismatchedImageBuild   = errors.New("Lambda returned a different MicroVM image build")
	errNegativeSnapshotSize   = errors.New("Lambda returned a negative MicroVM snapshot size")
	errSnapshotSizeOverflow   = errors.New("MicroVM snapshot sizes exceed the supported total")
	errConflictingLaunchImage = errors.New("choose one of --image and --image-archive")
	errImageRecipeCollision   = errors.New("image exists with different ownership or recipe")
	errImageUnavailable       = errors.New("MicroVM image is unavailable for launch")
	errInvalidInstanceID      = errors.New("invalid MicroVM ID")
	errUnmanagedInstance      = errors.New("instance is not managed by spotsh")
	errMismatchedInstanceID   = errors.New("Lambda returned a different MicroVM ID")
	errLaunchArgsType         = errors.New("MicroVM launch requires *microvm.LaunchArgs")
	errListArgsType           = errors.New("MicroVM inventory accepts no provider-specific list arguments")
	errPriceArgsType          = errors.New("MicroVM pricing accepts no provider-specific price arguments")
	errInvalidSSHIdentity     = errors.New("SSH identity is not a regular file")
	errInvalidBridgeEndpoint  = errors.New("Lambda returned an invalid HTTPS endpoint")
	errSSHAuthToken           = errors.New("Lambda failed to issue an SSH authentication token")
	errEmptySSHAuthToken      = errors.New("Lambda returned an empty SSH authentication token")
	errSSHBridgeConnection    = errors.New("could not establish the authenticated TLS WebSocket")
)
