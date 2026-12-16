/* Copyright © 2022-2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package ec2

const (
	DefaultTagPrefix = "spotsh"
	UserTagSuffix    = "user"
	OsTagSuffix      = "os"

	// VpnTagSuffix is the former EC2 instance tag suffix for VPN state.
	// Deprecated: spotsh tracks VPN sessions locally.
	VpnTagSuffix = "vpn"
)
