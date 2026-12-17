/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import "errors"

var (
	errNoRegion   = errors.New("no Lambda MicroVM region configured")
	errAllRegions = errors.New("expected a single Lambda MicroVM region, got \"all\"")
)
