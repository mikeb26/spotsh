/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */

// Package config stores spotsh's global and provider settings.
package config

import (
	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider"
)

// Settings holds defaults shared across providers. The CLI selects a
// provider when DefaultProvider is empty.
type Settings struct {
	DefaultProvider provider.ProviderID `json:",omitempty"`
	DefaultOS       string              `json:",omitempty"`
}

// OperatingSystem resolves the saved OS name or the built-in default.
func (s Settings) OperatingSystem() spotsh.OperatingSystem {
	if s.DefaultOS == "" {
		return spotsh.DefaultOperatingSystem
	}
	return spotsh.OsFromString(s.DefaultOS)
}
