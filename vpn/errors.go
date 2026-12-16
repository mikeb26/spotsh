/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package vpn

import (
	"errors"
	"fmt"
)

var (
	errIncompleteSession  = errors.New("VPN session requires a provider ID, region and instance ID")
	errUnsupportedGuestOS = fmt.Errorf("VPN server setup requires an Amazon Linux 2023 guest: %w", errors.ErrUnsupported)
)
