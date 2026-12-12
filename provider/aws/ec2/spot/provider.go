/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import "github.com/mikeb26/spotsh/provider"

// ID identifies the EC2 Spot provider.
const ID provider.ProviderID = "aws/ec2/spot"

// Provider provides EC2 Spot shell instances.
type Provider struct{}

// New creates an EC2 Spot provider without loading AWS or spotsh configuration.
func New() *Provider {
	return &Provider{}
}

// ID returns the provider ID without accessing AWS or local configuration.
func (*Provider) ID() provider.ProviderID {
	return ID
}
