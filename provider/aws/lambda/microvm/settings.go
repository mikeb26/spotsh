/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"github.com/mikeb26/spotsh/internal/config"
	"github.com/mikeb26/spotsh/provider"
)

type settings struct {
	DefaultRegion provider.RegionID                               `json:",omitempty"`
	Images        map[provider.RegionID]string                    `json:",omitempty"`
	Builds        map[string]map[provider.RegionID]buildResources `json:",omitempty"`
}

func (p *Provider) settingsFile() (config.File[settings], error) {
	path, err := config.ProviderPath(p.ID())
	return config.File[settings]{Path: path}, err
}

func (p *Provider) savedRegion() (provider.RegionID, error) {
	file, err := p.settingsFile()
	if err != nil {
		return "", err
	}
	settings, err := file.Load()
	return settings.DefaultRegion, err
}
