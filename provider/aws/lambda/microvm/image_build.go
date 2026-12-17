/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/mikeb26/spotsh/internal/config"
	"github.com/mikeb26/spotsh/provider"
)

// regionalDir returns the shared directory for image locks and instance records.
func regionalDir(region provider.RegionID) (string, error) {
	if err := validateRegion(region); err != nil {
		return "", err
	}
	root, err := config.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "microvms", string(region)), nil
}

// Serialize first use by local CLI processes. The service's unique image name
// and idempotency token also cover builders running on different machines.
func lockBuild(ctx context.Context, region provider.RegionID, imageARN string, progress io.Writer) (*os.File, error) {
	dir, err := regionalDir(region)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	scope := sha256.Sum256([]byte(imageARN))
	lock, err := os.OpenFile(filepath.Join(dir, fmt.Sprintf(".build-%x", scope[:16])), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	for first := true; ; first = false {
		if err = ctx.Err(); err != nil {
			lock.Close()
			return nil, err
		}
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return lock, nil
		}
		if errors.Is(err, syscall.EWOULDBLOCK) {
			if first {
				fmt.Fprintln(progress, "Waiting for another spotsh launch to finish setting up the MicroVM image...")
			}
			err = waitInterval(ctx, 100*time.Millisecond)
			if err == nil {
				continue
			}
		}
		lock.Close()
		return nil, err
	}
}
