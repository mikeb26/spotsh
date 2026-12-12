/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package config

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
)

func TestSaveReplacesFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "spotsh")
	file := File[map[string]string]{Path: filepath.Join(dir, "config.json")}
	if err := file.Save(map[string]string{"DefaultOS": "debian13"}); err != nil {
		t.Fatal(err)
	}
	assertMode(t, dir, 0700)
	assertMode(t, file.Path, 0600)
	old, err := os.Open(file.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if err := os.Chmod(file.Path, 0644); err != nil {
		t.Fatal(err)
	}
	if err := file.Save(map[string]string{"DefaultOS": "ubuntu26.04"}); err != nil {
		t.Fatal(err)
	}
	assertMode(t, file.Path, 0600)
	oldData, err := io.ReadAll(old)
	if err != nil || !strings.Contains(string(oldData), "debian13") {
		t.Fatalf("original open file contains %q, error %v", oldData, err)
	}
	settings, err := file.Load()
	if err != nil || settings["DefaultOS"] != "ubuntu26.04" {
		t.Fatalf("replacement settings %v, error %v", settings, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "config.json" {
		t.Fatalf("config directory entries %v, error %v", entries, err)
	}
}

func TestUpdateEditErrorPreservesFile(t *testing.T) {
	file := File[map[string]string]{Path: filepath.Join(t.TempDir(), "settings.json")}
	want := map[string]string{"DefaultOS": "debian13"}
	if err := file.Save(want); err != nil {
		t.Fatal(err)
	}
	editErr := errors.New("edit canceled")
	if err := file.Update(func(settings *map[string]string) error {
		(*settings)["DefaultOS"] = "ubuntu26.04"
		return editErr
	}); !errors.Is(err, editErr) {
		t.Fatalf("Update error = %v, want %v", err, editErr)
	}
	got, err := file.Load()
	if err != nil || !maps.Equal(got, want) {
		t.Fatalf("settings after failed edit %v, error %v, want %v", got, err, want)
	}
}

func TestSaveAndUpdateLockDirectory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	check := func() error {
		lock, err := os.Open(dir)
		if err != nil {
			return err
		}
		defer lock.Close()
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return fmt.Errorf("directory lock attempt = %v, want EWOULDBLOCK", err)
		}
		return nil
	}
	save := File[lockCheck]{Path: path}
	if err := save.Save(lockCheck{check: check}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	update := File[struct{}]{Path: path, Fallback: func() (struct{}, error) {
		return struct{}{}, check()
	}}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := update.Update(func(*struct{}) error { return check() }); err != nil {
		t.Fatalf("Update: %v", err)
	}
}

type lockCheck struct{ check func() error }

func (c lockCheck) MarshalJSON() ([]byte, error) { return []byte("{}"), c.check() }

func TestConcurrentRegionalUpdates(t *testing.T) {
	type settings struct{ Keys map[string]string }
	path := filepath.Join(t.TempDir(), "spotsh", "providers", "example.json")
	var writers sync.WaitGroup
	start := make(chan struct{})
	want := make(map[string]string)
	for i := range 12 {
		region := fmt.Sprintf("region-%d", i)
		want[region] = "shell-" + region
		writers.Go(func() {
			<-start
			file := File[settings]{Path: path}
			if err := file.Update(func(current *settings) error {
				if current.Keys == nil {
					current.Keys = make(map[string]string)
				}
				current.Keys[region] = "shell-" + region
				return nil
			}); err != nil {
				t.Error(err)
			}
		})
	}
	close(start)
	writers.Wait()
	file := File[settings]{Path: path}
	got, err := file.Load()
	if err != nil || !maps.Equal(got.Keys, want) {
		t.Fatalf("saved regional keys %v, error %v, want %v", got.Keys, err, want)
	}
}

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("mode for %s = %04o, want %04o", path, got, want)
	}
}
