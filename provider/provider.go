/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */

// Package provider defines the compute provider contract used by spotsh.
package provider

import (
	"context"
	"io"

	"github.com/mikeb26/spotsh"
)

// ProviderID identifies a registered provider for selection and configuration.
type ProviderID string

// RegionID is a provider's identifier for a region.
type RegionID string

// LaunchArgs supplies provider-specific overrides for a single launch.
type LaunchArgs interface {
	// ProviderID identifies the provider that defines this argument type.
	ProviderID() ProviderID
}

// ListArgs selects provider-specific sections of a regional inventory report.
type ListArgs interface {
	// ProviderID identifies the provider that defines this argument type.
	ProviderID() ProviderID
}

// PriceOptions selects the output format for a pricing report.
type PriceOptions struct {
	// CSV selects CSV output. The default is a human-readable table.
	CSV bool
}

// PriceArgs supplies provider-specific options for a pricing report.
type PriceArgs interface {
	// ProviderID identifies the provider that defines this argument type.
	ProviderID() ProviderID
}

// Provider finds resources and launches instances in the selected account or
// project. Callers may query multiple regions concurrently on the same Provider.
// Returned resources retain the provider and location needed for their operations.
// An unsupported operation returns an error wrapping errors.ErrUnsupported.
type Provider interface {
	// ID returns the registered provider ID and is available offline.
	ID() ProviderID

	// Configure edits and saves the provider's settings using in and out.
	// regionHint is the explicitly requested region, or empty if omitted.
	Configure(ctx context.Context, regionHint RegionID, in io.Reader, out io.Writer) error

	// ResolveRegion chooses the first nonempty region from requested, the
	// provider's saved region, and the vendor's configured default. It
	// returns the validated region or an error.
	ResolveRegion(ctx context.Context, requested RegionID) (RegionID, error)

	// ListRegions returns the regions available to this provider in the account.
	ListRegions(ctx context.Context) ([]RegionID, error)

	// ListInstances returns all spotsh-managed instances in the region.
	// It returns an error if it cannot read every page.
	ListInstances(ctx context.Context, region RegionID) ([]spotsh.Instance, error)

	// LookupInstance finds a spotsh-managed instance by exact ID in the region.
	LookupInstance(ctx context.Context, region RegionID, id spotsh.InstanceID) (spotsh.Instance, error)

	// Launch creates an instance in the region and returns it with its ID.
	// The provider checks that an explicit image can launch in the region.
	// The returned instance may still be booting.
	//
	// Launch accepts nil or the provider's own concrete type for args.
	// It rejects a type mismatch before making any cloud API calls.
	// For omitted fields, it uses saved settings, then built-in defaults.
	Launch(ctx context.Context, region RegionID, opts spotsh.InstanceLaunchOptions, args LaunchArgs) (spotsh.Instance, error)

	// ListImages returns the user's image inventory in the region.
	// It returns an error if it cannot read every page.
	ListImages(ctx context.Context, region RegionID) ([]spotsh.Image, error)

	// LookupImage finds an image by exact ID in the region, including
	// launchable shared or public images.
	LookupImage(ctx context.Context, region RegionID, id spotsh.ImageID) (spotsh.Image, error)

	// ListExtras returns human-readable information about other resources in
	// the region. It accepts nil or the provider's own concrete type for args
	// and returns an empty string and nil when it has nothing to add.
	ListExtras(ctx context.Context, region RegionID, args ListArgs) (string, error)

	// Prices returns one formatted pricing report for the selected regions.
	// It accepts nil for default arguments or the provider's own concrete
	// argument type and rejects a type mismatch before making cloud API calls.
	Prices(ctx context.Context, regions []RegionID, opts PriceOptions, args PriceArgs) (string, error)
}
