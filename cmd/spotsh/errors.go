/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import "errors"

var (
	errAggregateRegion          = errors.New("--region all is only supported for info and price")
	errConflictingAMIFlags      = errors.New("--ami and --ami-name are mutually exclusive; choose one but not both flags simultaneously")
	errConflictingOSAndAMIFlags = errors.New("--os is mutually exclusive with --ami or --ami-name; choose one only")
	errMissingAMIUserFlag       = errors.New("--user must be specified when launching by AMI id or AMI name so that spotsh knows which user to ssh as in the future")
	errUnexpectedUserFlag       = errors.New("--user is automatically determined by default or when --os is specified")
	errMissingAMINameFlag       = errors.New("--name must be specified when creating an AMI")
	errNoRunningInstances       = errors.New("No spotsh instances running")
	errNoBackendsToConfigure    = errors.New("no backends registered for configuration")
	errVPNUnsupportedOS         = errors.New("spotsh vpn is only currently supported on Amazon Linux 2023 spot instances")
	errMissingVPNAction         = errors.New("spotsh vpn <start|stop> must be specified")
	errLatestReleaseMissingTag  = errors.New("Could not parse " + latestReleaseURL)
)
