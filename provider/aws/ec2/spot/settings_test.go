/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/mikeb26/spotsh/internal/config"
	"github.com/mikeb26/spotsh/provider"
)

func TestSpotSettingsMigration(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	configDir, err := config.Dir()
	if err != nil {
		t.Fatal(err)
	}
	legacyPath := filepath.Join(configDir, "prefs.json")
	spotPath := filepath.Join(configDir, "providers", "aws", "ec2", "spot.json")
	p := New()

	const east, west provider.RegionID = "us-east-1", "us-west-2"
	builtIn := LaunchEc2SpotArgs{
		InstanceTypes:    DefaultInstanceTypes,
		MaxSpotPrice:     DefaultMaxSpotPrice,
		RootVolSizeInGiB: DefaultRootVolSizeInGiB,
	}
	check := func(defaultRegion provider.RegionID, eastWant, westWant LaunchEc2SpotArgs) {
		t.Helper()
		s, err := p.loadSettings()
		if err != nil {
			t.Fatal(err)
		}
		if s.DefaultRegion != defaultRegion {
			t.Errorf("default region = %q, want %q", s.DefaultRegion, defaultRegion)
		}
		for _, tc := range []struct {
			region provider.RegionID
			want   LaunchEc2SpotArgs
		}{{east, eastWant}, {west, westWant}} {
			got := s.launchDefaults(tc.region)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("%s settings = %+v, want %+v", tc.region, got, tc.want)
			}
			got.InstanceTypes[0] = "changed-by-caller"
			if again := s.launchDefaults(tc.region); again.InstanceTypes[0] == "changed-by-caller" {
				t.Errorf("%s defaults share instance types with a previous call", tc.region)
			}
		}
	}

	check("", builtIn, builtIn)
	if _, err := os.Stat(configDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat config directory after reading absent settings = %v, want absent", err)
	}

	const legacy = `{
		"Os":"debian13",
		"InstanceTypes":["c6a.large"],
		"KeyPairs":{"us-east-1":"legacy-east","us-west-2":"legacy-west"},
		"SecurityGroups":{"us-east-1":"sg-legacy-east","us-west-2":"sg-legacy-west"},
		"MaxSpotPrice":"0.13",
		"RootVolSizeInGiB":96
	}`
	writeSpotSettingsFixture(t, legacyPath, legacy)
	legacyEast := LaunchEc2SpotArgs{
		InstanceTypes:    []types.InstanceType{"c6a.large"},
		KeyPair:          "legacy-east",
		SecurityGroupId:  "sg-legacy-east",
		MaxSpotPrice:     "0.13",
		RootVolSizeInGiB: 96,
	}
	legacyWest := legacyEast
	legacyWest.KeyPair = "legacy-west"
	legacyWest.SecurityGroupId = "sg-legacy-west"
	check("", legacyEast, legacyWest)

	global, err := config.GlobalFile()
	if err != nil {
		t.Fatal(err)
	}
	if err := global.Save(config.Settings{DefaultProvider: ID, DefaultOS: "ubuntu26.04"}); err != nil {
		t.Fatal(err)
	}
	check("", legacyEast, legacyWest)
	if _, err := os.Stat(spotPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat Spot file after global save = %v, want absent", err)
	}
	if data, err := os.ReadFile(legacyPath); err != nil || string(data) != legacy {
		t.Fatalf("legacy preferences after global save = %q, error %v", data, err)
	}

	writeSpotSettingsFixture(t, spotPath, `{
		"DefaultRegion":"us-west-2",
		"KeyPairs":{"us-east-1":"new-east","us-west-2":"new-west"},
		"SecurityGroups":{"us-west-2":"sg-new-west"},
		"RootVolSizeInGiB":120
	}`)
	newEast := builtIn
	newEast.KeyPair = "new-east"
	newEast.RootVolSizeInGiB = 120
	newWest := newEast
	newWest.KeyPair = "new-west"
	newWest.SecurityGroupId = "sg-new-west"
	check(west, newEast, newWest)
}

func TestSpotMalformedSettingsPath(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	p := New()
	file, err := p.settingsFile()
	if err != nil {
		t.Fatal(err)
	}
	legacyPath, err := config.LegacyPath()
	if err != nil {
		t.Fatal(err)
	}
	writeSpotSettingsFixture(t, legacyPath, `{"MaxSpotPrice":"0.13"}`)
	writeSpotSettingsFixture(t, file.Path, `{"RootVolSizeInGiB":`)

	if _, err := p.loadSettings(); err == nil || !strings.Contains(err.Error(), file.Path) {
		t.Fatalf("load error = %v, want error for %s", err, file.Path)
	}
}

func writeSpotSettingsFixture(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}
