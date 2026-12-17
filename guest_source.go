/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spotsh

import (
	"embed"
	"io/fs"
)

// We embed the guest sources at the module root to work around a limitation
// of //go:embed. Patterns are relative to the declaring package's directory
// and cannot contain "..", so the MicroVM provider cannot embed go.mod
// or go.sum from its own directory. Embedding the guest here also preserves
// the module-relative paths that the Go compiler expects.
//
// Plain Go builds bundle these sources for Lambda to compile. Even builds
// that ship a precompiled guest use the source archive to derive the same
// recipe name and version, so both can reuse an existing image.
//
//go:embed go.mod go.sum
//go:embed provider/aws/lambda/microvm/cmd/microvm-guest/*.go
//go:embed provider/aws/lambda/microvm/internal/ports/ports.go
var microVMGuestSource embed.FS

// MicroVMGuestSource returns the module files and Go sources for building the
// guest from the same revision as the host. The paths are module-relative.
func MicroVMGuestSource() fs.FS {
	return microVMGuestSource
}
