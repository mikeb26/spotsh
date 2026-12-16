/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import "errors"

var (
	errNoInstances             = errors.New("no spotsh instances")
	errAmbiguousInstances      = errors.New("multiple spotsh instances found, choose one with --instance-id")
	errAggregateRegion         = errors.New("--region all is only supported for info and price")
	errMissingImageName        = errors.New("--name must be specified when creating an image")
	errNoRunningInstances      = errors.New("No spotsh instances running")
	errNoBackendsToConfigure   = errors.New("no backends registered for configuration")
	errVPNUnsupportedOS        = errors.New("spotsh vpn is only currently supported on Amazon Linux 2023 spot instances")
	errMissingVPNAction        = errors.New("spotsh vpn <start|stop> must be specified")
	errLatestReleaseMissingTag = errors.New("Could not parse " + latestReleaseURL)
)
