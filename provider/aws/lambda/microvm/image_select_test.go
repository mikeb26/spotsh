/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type cancelWaiting struct {
	message string
	cancel  context.CancelFunc
}

func (w cancelWaiting) Write(data []byte) (int, error) {
	if strings.Contains(string(data), w.message) {
		w.cancel()
	}
	return len(data), nil
}

func TestMicroVMImageBuildLockOffline(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const image = testOwnedImage

	if file, err := lockBuild(ctx, "../escape", image, nil); err == nil {
		file.Close()
		t.Fatal("invalid region accepted")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("invalid region wrote to the config directory: %v, %v", entries, err)
	}

	first, err := lockBuild(ctx, testRegion, image, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if path, want := filepath.Dir(first.Name()), filepath.Join(dir, "spotsh", "microvms", testRegion); path != want {
		t.Fatalf("build lock directory = %s, want %s", path, want)
	}
	progress := cancelWaiting{message: "Waiting for another spotsh launch", cancel: cancel}
	if second, err := lockBuild(ctx, testRegion, image, progress); !errors.Is(err, context.Canceled) {
		if second != nil {
			second.Close()
		}
		t.Fatalf("lock error = %v, want context cancellation", err)
	}
}
