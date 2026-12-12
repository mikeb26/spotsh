/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package config

import "path/filepath"

// GlobalFile resolves global preferences and their legacy OS fallback.
func GlobalFile() (File[Settings], error) {
	dir, err := Dir()
	if err != nil {
		return File[Settings]{}, err
	}
	legacy := File[struct{ Os string }]{Path: filepath.Join(dir, legacyFileName)}
	return File[Settings]{
		Path: filepath.Join(dir, "config.json"),
		Fallback: func() (Settings, error) {
			settings, err := legacy.Load()
			return Settings{DefaultOS: settings.Os}, err
		},
	}, nil
}
