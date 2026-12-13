/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import "errors"

// InventoryEnrichmentError accompanies partial instance details or inventory
// sections when one or more EC2 queries fail.
type InventoryEnrichmentError struct {
	err error
}

func (e *InventoryEnrichmentError) Error() string {
	return "some EC2 inventory details are unavailable: " + e.err.Error()
}

func (e *InventoryEnrichmentError) Unwrap() error {
	return e.err
}

var (
	errConflictingAMI          = errors.New("AMI ID and AMI name are mutually exclusive")
	errLoginOverride           = errors.New("a login user override requires an AMI ID or name")
	errMissingAMILogin         = errors.New("user must be specified when AMI ID or name is specified")
	errInstanceNotFound        = errors.New("managed instance not found")
	errMissingInstanceID       = errors.New("missing EC2 instance ID")
	errNoEC2Region             = errors.New("no EC2 region configured, specify a region or set a default")
	errAllEC2Regions           = errors.New(`expected a single EC2 region, got "all"`)
	errRepeatedPaginationToken = errors.New("repeated EC2 pagination token")
	errNoPriceTypes            = errors.New("Could not fetch spot prices: please specify 1 or more instance types")
	errNoPriceRegions          = errors.New("select at least one region for EC2 Spot pricing")
	errNoPriceQuotes           = errors.New("no EC2 Spot quotes for the requested instance types")
	errPriceArgsType           = errors.New("EC2 Spot pricing requires *spot.PriceArgs")
	errListArgsType            = errors.New("EC2 Spot inventory requires *spot.ListArgs")
)
