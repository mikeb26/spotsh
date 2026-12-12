/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import (
	"slices"

	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/mikeb26/spotsh/internal/config"
	"github.com/mikeb26/spotsh/provider"
)

// settings holds the user's saved EC2 Spot preferences. Empty fields defer
// to the provider's defaults.
type settings struct {
	DefaultRegion    provider.RegionID            `json:",omitempty"`
	InstanceTypes    []types.InstanceType         `json:",omitempty"`
	KeyPairs         map[provider.RegionID]string `json:",omitempty"`
	SecurityGroups   map[provider.RegionID]string `json:",omitempty"`
	MaxSpotPrice     string                       `json:",omitempty"`
	RootVolSizeInGiB int32                        `json:",omitempty"`
}

func (p *Provider) settingsFile() (config.File[settings], error) {
	path, err := config.ProviderPath(p.ID())
	if err != nil {
		return config.File[settings]{}, err
	}
	legacyPath, err := config.LegacyPath()
	if err != nil {
		return config.File[settings]{}, err
	}
	// The Spot fields have the same JSON names as the shipped preferences.
	// DefaultRegion is new, and the old Os field is handled by global config.
	legacy := config.File[settings]{Path: legacyPath}
	return config.File[settings]{Path: path, Fallback: legacy.Load}, nil
}

func (p *Provider) loadSettings() (settings, error) {
	file, err := p.settingsFile()
	if err != nil {
		return settings{}, err
	}
	return file.Load()
}

// LocalLaunchDefaults returns the effective Spot settings for a region
// without contacting AWS. The global OS preference is read separately.
func LocalLaunchDefaults(region provider.RegionID) (LaunchEc2SpotArgs, error) {
	saved, err := New().loadSettings()
	if err != nil {
		return LaunchEc2SpotArgs{}, err
	}
	return saved.launchDefaults(region), nil
}

func (s settings) launchDefaults(region provider.RegionID) LaunchEc2SpotArgs {
	instanceTypes := s.InstanceTypes
	if len(instanceTypes) == 0 {
		instanceTypes = DefaultInstanceTypes
	}
	maxPrice := s.MaxSpotPrice
	if maxPrice == "" {
		maxPrice = DefaultMaxSpotPrice
	}
	rootVolumeSize := s.RootVolSizeInGiB
	if rootVolumeSize == 0 {
		rootVolumeSize = DefaultRootVolSizeInGiB
	}
	// EC2 launch resolves an empty key pair or security group in its region.
	return LaunchEc2SpotArgs{
		InstanceTypes:    slices.Clone(instanceTypes),
		KeyPair:          s.KeyPairs[region],
		SecurityGroupId:  s.SecurityGroups[region],
		MaxSpotPrice:     maxPrice,
		RootVolSizeInGiB: rootVolumeSize,
	}
}
