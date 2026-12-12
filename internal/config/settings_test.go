/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package config

import (
	"testing"

	"github.com/mikeb26/spotsh"
)

func TestSettingsOperatingSystem(t *testing.T) {
	for _, test := range []struct {
		name string
		want spotsh.OperatingSystem
	}{
		{"", spotsh.AmazonLinux2023},
		{"debian13", spotsh.Debian13},
		{"unknown-release", spotsh.OsInvalid},
	} {
		settings := Settings{DefaultOS: test.name}
		if got := settings.OperatingSystem(); got != test.want {
			t.Errorf("operating system for %q = %s, want %s", test.name, got, test.want)
		}
	}
}
