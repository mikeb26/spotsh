/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package config

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider"
)

func TestConfigPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "custom-config"))
	root, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "spotsh")
	global, err := GlobalFile()
	if err != nil || global.Path != filepath.Join(dir, "config.json") {
		t.Fatalf("global config path %q, error %v", global.Path, err)
	}
	legacy, err := LegacyPath()
	if err != nil || legacy != filepath.Join(dir, "prefs.json") {
		t.Fatalf("legacy config path %q, error %v", legacy, err)
	}
	for _, id := range []provider.ProviderID{"aws/ec2/spot", "aws/lambda/microvm"} {
		path, err := ProviderPath(id)
		want := filepath.Join(dir, "providers", string(id)+".json")
		if err != nil || path != want {
			t.Errorf("provider %s config path %q, error %v, want %q", id, path, err, want)
		}
	}
	for _, id := range []provider.ProviderID{"", ".", "../spot", "/aws/ec2/spot", "aws//spot", `aws\ec2\spot`} {
		if _, err := ProviderPath(id); err == nil {
			t.Errorf("invalid ID %q accepted", id)
		}
	}
	settings, err := global.Load()
	if err != nil || settings.OperatingSystem() != spotsh.AmazonLinux2023 || settings.DefaultProvider != "" {
		t.Fatalf("settings for a new user %+v, error %v", settings, err)
	}
	assertMissing(t, root)
}

func TestIndependentMigration(t *testing.T) {
	for _, first := range []string{"global", "provider"} {
		t.Run(first+"-first", func(t *testing.T) {
			global, regional, legacyPath := migrationFiles(t)
			const legacy = `{"Os":"debian13","KeyPairs":{"us-east-1":"east","us-west-2":"west"},"MaxSpotPrice":"0.08"}`
			if err := os.MkdirAll(filepath.Dir(legacyPath), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(legacyPath, []byte(legacy), 0600); err != nil {
				t.Fatal(err)
			}
			legacyInfo := statFile(t, legacyPath)
			assertGlobal := func(want Settings) {
				t.Helper()
				got, err := global.Load()
				if err != nil || got != want {
					t.Fatalf("global settings %+v, error %v, want %+v", got, err, want)
				}
			}
			assertRegional := func(east string) {
				t.Helper()
				want := map[string]string{"us-east-1": east, "us-west-2": "west"}
				got, err := regional.Load()
				if err != nil || !maps.Equal(got.KeyPairs, want) {
					t.Fatalf("regional keys %v, error %v, want %v", got.KeyPairs, err, want)
				}
			}
			legacyGlobal := Settings{DefaultOS: "debian13"}
			newGlobal := Settings{DefaultProvider: "aws/lambda/microvm", DefaultOS: "ubuntu26.04"}
			saveGlobal := func() {
				t.Helper()
				if err := global.Save(newGlobal); err != nil {
					t.Fatal(err)
				}
			}
			saveRegional := func() {
				t.Helper()
				if err := regional.Update(func(settings *regionalSettings) error {
					settings.KeyPairs["us-east-1"] = "new-east"
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}

			assertGlobal(legacyGlobal)
			assertRegional("east")
			assertMissing(t, global.Path)
			assertMissing(t, filepath.Join(filepath.Dir(legacyPath), "providers"))

			if first == "global" {
				saveGlobal()
				before := statFile(t, global.Path)
				assertRegional("east")
				assertMissing(t, regional.Path)
				saveRegional()
				assertSameFile(t, global.Path, before)
			} else {
				saveRegional()
				before := statFile(t, regional.Path)
				assertGlobal(legacyGlobal)
				assertMissing(t, global.Path)
				saveGlobal()
				assertSameFile(t, regional.Path, before)
			}
			assertGlobal(newGlobal)
			assertRegional("new-east")
			assertMode(t, filepath.Dir(regional.Path), 0700)
			assertMode(t, regional.Path, 0600)
			assertSameFile(t, legacyPath, legacyInfo)
			got, err := os.ReadFile(legacyPath)
			if err != nil || string(got) != legacy {
				t.Fatalf("legacy preferences after migration %q, error %v", got, err)
			}
		})
	}
}

func TestMalformedConfigNamesItsPath(t *testing.T) {
	global, regional, legacyPath := migrationFiles(t)
	for _, tc := range []struct {
		name, path, data string
		load             func() error
	}{
		{"global", global.Path, `{"DefaultOS":42}`, func() error { _, err := global.Load(); return err }},
		{"provider", regional.Path, `{"KeyPairs":`, func() error { _, err := regional.Load(); return err }},
		{"legacy", legacyPath, `null`, func() error { _, err := global.Load(); return err }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.MkdirAll(filepath.Dir(tc.path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(tc.path, []byte(tc.data), 0600); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.Remove(tc.path); err != nil {
					t.Error(err)
				}
			})
			if err := tc.load(); err == nil || !strings.Contains(err.Error(), tc.path) {
				t.Fatalf("load error = %v, want error for %s", err, tc.path)
			}
			got, err := os.ReadFile(tc.path)
			if err != nil || string(got) != tc.data {
				t.Fatalf("malformed file after load %q, error %v", got, err)
			}
		})
	}
}

type regionalSettings struct{ KeyPairs map[string]string }

func migrationFiles(t *testing.T) (File[Settings], File[regionalSettings], string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	global, err := GlobalFile()
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := LegacyPath()
	if err != nil {
		t.Fatal(err)
	}
	path, err := ProviderPath("aws/ec2/spot")
	if err != nil {
		t.Fatal(err)
	}
	old := File[regionalSettings]{Path: legacy}
	return global, File[regionalSettings]{Path: path, Fallback: old.Load}, legacy
}

func assertMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat %s = %v, want it to be absent", path, err)
	}
}

func statFile(t *testing.T, path string) os.FileInfo {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func assertSameFile(t *testing.T, path string, before os.FileInfo) {
	t.Helper()
	after := statFile(t, path)
	if !os.SameFile(before, after) || before.ModTime() != after.ModTime() {
		t.Errorf("%s changed during another file's save", path)
	}
}
