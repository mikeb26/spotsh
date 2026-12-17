/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */

// Package microvm provides AWS Lambda MicroVM shell instances.
package microvm

import "github.com/mikeb26/spotsh/provider"

// ID identifies the Lambda MicroVM provider.
const ID provider.ProviderID = "aws/lambda/microvm"

// Provider supplies the regional Lambda MicroVM operations.
type Provider struct{}

// New creates a provider without loading AWS or spotsh configuration.
func New() *Provider {
	return &Provider{}
}

// ID returns the provider ID without accessing AWS or local configuration.
func (*Provider) ID() provider.ProviderID {
	return ID
}
