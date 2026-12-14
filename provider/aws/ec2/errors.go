/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package ec2

import "errors"

var (
	errListedAMIWithoutID      = errors.New("list account-owned AMIs: EC2 returned an image without an ID")
	errMissingAMIOS            = errors.New("Must specify os type to determine latest ami")
	errConflictingAMI          = errors.New("Ami id and ami name are mutually exclusive; please specify one or the other")
	errMissingAMIID            = errors.New("AMI ID is required")
	errNoNewAMIID              = errors.New("EC2 returned no ID for the new AMI")
	errNegativeSnapshotSize    = errors.New("EC2 returned a negative snapshot size")
	errNoDefaultVPC            = errors.New("Could not find default VPC")
	errRepeatedPaginationToken = errors.New("EC2 repeated a pagination token")
	errSSHKeyNotCryptoPublic   = errors.New("Failed to convert sshPubKey2Test into sshCryptoPubKey2Test")
	errPublicKeyNotComparable  = errors.New("Failed to convert cryptoPubKey2Test to pubKey2Test")
)
