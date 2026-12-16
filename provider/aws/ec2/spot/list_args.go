/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import "github.com/mikeb26/spotsh/provider"

// ListArgs selects EC2 resources to report alongside instances and images.
type ListArgs struct {
	Keys bool
	VPCs bool
}

var _ provider.ListArgs = (*ListArgs)(nil)

// ProviderID identifies the provider that accepts these arguments.
func (*ListArgs) ProviderID() provider.ProviderID {
	return ID
}
