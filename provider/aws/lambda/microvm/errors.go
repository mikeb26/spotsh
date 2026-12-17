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
)
