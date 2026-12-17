/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import "testing"

func TestBuildResourceChoices(t *testing.T) {
	l := buildLocation{"aws", "000000000000", testRegion}
	defaults, err := l.resources(buildResources{})
	if err != nil || !defaults.ManageBucket || !defaults.ManageRole || defaults.Bucket == "" || defaults.RoleARN == "" {
		t.Fatalf("defaults = %+v, %v", defaults, err)
	}
	if again, err := l.resources(defaults); err != nil || again != defaults {
		t.Fatalf("restoring defaults = %+v, %v", again, err)
	}
	for _, other := range []buildLocation{{"aws", "000000000001", testRegion}, {"aws", l.account, testWest}, {"aws-us-gov", l.account, testRegion}} {
		got, err := other.resources(buildResources{})
		if err != nil || got.Bucket == defaults.Bucket || got.RoleARN == defaults.RoleARN {
			t.Fatalf("names overlap in another account or region: %+v, %v", got, err)
		}
	}
	existing := buildResources{Bucket: defaults.Bucket, RoleARN: defaults.RoleARN}
	if got, err := l.resources(existing); err != nil || got != existing {
		t.Fatalf("existing resources = %+v, %v", got, err)
	}
	for _, invalid := range []buildResources{{Bucket: "s3://wrong/prefix"}, {RoleARN: "arn:aws:lambda:us-east-1:000000000000:microvm-image:custom"}, {RoleARN: "arn:aws:iam::000000000001:role/builder"}} {
		if _, err := l.resources(invalid); err == nil {
			t.Errorf("accepted invalid resource choice %+v", invalid)
		}
	}
}
