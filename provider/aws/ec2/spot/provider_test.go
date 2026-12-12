/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import "testing"

func TestSpotProviderIDOffline(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AWS_PROFILE", "missing-spot-profile")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")

	if got := New().ID(); got != "aws/ec2/spot" {
		t.Fatalf("provider ID = %q, want aws/ec2/spot", got)
	}
}
