/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import "errors"

var (
	errNoEC2Region   = errors.New("no EC2 region configured, specify a region or set a default")
	errAllEC2Regions = errors.New(`expected a single EC2 region, got "all"`)
)
