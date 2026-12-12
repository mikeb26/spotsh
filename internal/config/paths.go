/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mikeb26/spotsh/provider"
)

const legacyFileName = "prefs.json"

// Dir returns the user's spotsh config directory without creating it.
func Dir() (string, error) {
	root, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("find user config directory: %w", err)
	}
	return filepath.Join(root, "spotsh"), nil
}

// LegacyPath returns the path to shipped flat preferences.
func LegacyPath() (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, legacyFileName), nil
}

// ProviderPath resolves the file for a registered provider ID.
func ProviderPath(id provider.ProviderID) (string, error) {
	name, err := filepath.Localize(string(id))
	if err != nil || name == "." || strings.Contains(string(id), "\\") {
		return "", fmt.Errorf("invalid provider ID %q", id)
	}
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "providers", name+".json"), nil
}
