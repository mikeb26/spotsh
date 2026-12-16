/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"os"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/internal/config"
	"github.com/mikeb26/spotsh/provider/aws/ec2/spot"
)

func TestLegacyLaunchSettingsOffline(t *testing.T) {
	newDispatchCLI(t, "")
	legacy, err := config.LegacyPath()
	if err != nil {
		t.Fatal(err)
	}
	path, err := config.ProviderPath(spot.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	defaults, err := newLaunchArgsFromSettings("us-east-1")
	if err != nil || defaults.Os != spotsh.DefaultOperatingSystem ||
		!slices.Equal(defaults.InstanceTypes, spot.DefaultInstanceTypes) ||
		defaults.MaxSpotPrice != spot.DefaultMaxSpotPrice || defaults.RootVolSizeInGiB != spot.DefaultRootVolSizeInGiB {
		t.Fatalf("built-in launch defaults = %+v, %v", defaults, err)
	}

	const old = `{"Os":"debian13","InstanceTypes":["c5.large"],"KeyPairs":{"us-east-1":"old-key"}}`
	if err := os.WriteFile(legacy, []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	defaults, err = newLaunchArgsFromSettings("us-east-1")
	if err != nil || defaults.Os != spotsh.Debian13 || defaults.KeyPair != "old-key" ||
		!slices.Equal(defaults.InstanceTypes, []types.InstanceType{"c5.large"}) {
		t.Fatalf("legacy launch defaults = %+v, %v", defaults, err)
	}

	global, err := config.GlobalFile()
	if err != nil {
		t.Fatal(err)
	}
	if err := global.Save(config.Settings{DefaultOS: "ubuntu24.04"}); err != nil {
		t.Fatal(err)
	}
	const saved = `{"InstanceTypes":["c6a.large"],"KeyPairs":{"us-east-1":"new-key","us-west-2":"west-key"},"SecurityGroups":{"us-east-1":"sg-east","us-west-2":"sg-west"},"MaxSpotPrice":"0.17","RootVolSizeInGiB":96}`
	if err := os.WriteFile(path, []byte(saved), 0600); err != nil {
		t.Fatal(err)
	}
	defaults, err = newLaunchArgsFromSettings("us-east-1")
	if err != nil || defaults.Os != spotsh.Ubuntu24_04 || defaults.KeyPair != "new-key" ||
		defaults.SecurityGroupId != "sg-east" || !slices.Equal(defaults.InstanceTypes, []types.InstanceType{"c6a.large"}) ||
		defaults.MaxSpotPrice != "0.17" || defaults.RootVolSizeInGiB != 96 {
		t.Fatalf("migrated launch defaults = %+v, %v", defaults, err)
	}
	defaults, err = newLaunchArgsFromSettings("us-west-2")
	if err != nil || defaults.KeyPair != "west-key" || defaults.SecurityGroupId != "sg-west" {
		t.Fatalf("migrated defaults in us-west-2 = %+v, %v", defaults, err)
	}
}
