//go:build spotsh_prebuilt_guest

/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import _ "embed"

//go:embed image/spotsh-microvm.zip
var prebuiltArchive string
