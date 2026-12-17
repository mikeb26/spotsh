/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import "github.com/mikeb26/spotsh/provider"

// LaunchArgs supplies overrides for a single Lambda MicroVM launch.
type LaunchArgs struct {
	ImageArchive string
}

var _ provider.LaunchArgs = (*LaunchArgs)(nil)

// NewLaunchArgs creates launch arguments that inherit the provider defaults.
func NewLaunchArgs() *LaunchArgs {
	return &LaunchArgs{}
}

// ProviderID identifies the provider that accepts these arguments.
func (*LaunchArgs) ProviderID() provider.ProviderID {
	return ID
}
