/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import "errors"

var (
	errEmptyImageArchive      = errors.New("supply a file for --image-archive")
	errConflictingLaunchImage = errors.New("choose one of --image and --image-archive")
)
