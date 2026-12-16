/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package vpn

import "errors"

var errIncompleteSession = errors.New("VPN session requires a provider ID, region and instance ID")
