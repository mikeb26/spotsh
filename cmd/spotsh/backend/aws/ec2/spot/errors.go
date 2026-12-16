/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import "errors"

var (
	ErrConflictingImageAliases  = errors.New("--image and --ami specify different image IDs")
	ErrConflictingAMIFlags      = errors.New("--image (or --ami) and --ami-name are mutually exclusive")
	ErrConflictingOSAndAMIFlags = errors.New("--os is mutually exclusive with --image, --ami, and --ami-name")
	ErrUnexpectedUserFlag       = errors.New("--user is automatically determined by default or when --os is specified")
)
