/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package vpn

import (
	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider"
)

// Session identifies the remote instance for the active local WireGuard tunnel.
type Session struct {
	ProviderID provider.ProviderID `json:"provider_id"`
	Region     provider.RegionID   `json:"region"`
	InstanceID spotsh.InstanceID   `json:"instance_id"`
}
