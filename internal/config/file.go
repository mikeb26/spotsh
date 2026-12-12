/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// File stores a JSON object. Fallback supplies settings when Path is absent.
// Providers supply their own settings type and any applicable legacy fallback.
type File[T any] struct {
	Path     string
	Fallback func() (T, error)
}

// ReadJSON decodes a config object and includes its path in any error.
func ReadJSON(path string, dst any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) {
		return fmt.Errorf("read %s: expected a JSON object", path)
	}
	if err := json.Unmarshal(data, dst); err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	return nil
}

// Load reads the current settings without creating any files or directories.
// If Path is absent and Fallback is nil, it returns the zero value of T.
func (f File[T]) Load() (T, error) {
	var settings T
	err := ReadJSON(f.Path, &settings)
	if errors.Is(err, os.ErrNotExist) {
		if f.Fallback != nil {
			return f.Fallback()
		}
		return settings, nil
	}
	return settings, err
}

// Save atomically replaces the file with the supplied settings.
func (f File[T]) Save(settings T) error {
	return f.withLock(func() error {
		return f.replace(settings)
	})
}

// Update reads the latest settings and applies an edit under the writer lock.
// Callers finish prompts and other external work before calling Update so the
// callback can apply only the fields the user changed.
func (f File[T]) Update(edit func(*T) error) error {
	return f.withLock(func() error {
		settings, err := f.Load()
		if err != nil {
			return err
		}
		if err := edit(&settings); err != nil {
			return err
		}
		return f.replace(settings)
	})
}

func (f File[T]) withLock(write func() error) error {
	dir := filepath.Dir(f.Path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	// The directory's inode stays in place when the settings file is replaced.
	lock, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer lock.Close()
	for {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return fmt.Errorf("lock %s: %w", dir, err)
		}
		return write()
	}
}

// replace writes a private temporary file on the same filesystem and publishes
// it with one rename. The caller holds the writer lock.
func (f File[T]) replace(settings T) error {
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s: %w", f.Path, err)
	}
	if data[0] != '{' {
		return fmt.Errorf("encode %s: expected a JSON object", f.Path)
	}
	tmp, err := os.CreateTemp(filepath.Dir(f.Path), ".config-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if err := tmp.Chmod(0600); err != nil {
		return err
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), f.Path)
}
