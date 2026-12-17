/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"archive/zip"
	"crypto/sha256"
	"fmt"
	"io"
)

type imageRecipe struct {
	name, version string
	digest        []byte
	archive       *io.SectionReader
}

// Bump the revision for build parameters outside the archive, such as hooks.
const recipeRevision = "v2"

func readRecipe(prefix string, src io.ReaderAt, size int64) (imageRecipe, error) {
	var r imageRecipe
	if err := r.setArchive(src, size); err != nil {
		return imageRecipe{}, err
	}
	r.name = fmt.Sprintf("%s-%s-%x", prefix, recipeRevision, r.digest[:8])
	r.version = fmt.Sprintf("%s-%x", recipeRevision, r.digest)
	return r, nil
}

func (r *imageRecipe) setArchive(src io.ReaderAt, size int64) error {
	z, err := zip.NewReader(src, size)
	if err != nil {
		return fmt.Errorf("opening image archive: %w", err)
	}
	var dockerfile *zip.File
	for _, file := range z.File {
		if file.Name != "Dockerfile" {
			continue
		}
		if dockerfile != nil || !file.Mode().IsRegular() {
			return errInvalidImageDockerfile
		}
		dockerfile = file
	}
	if dockerfile == nil {
		return errMissingImageDockerfile
	}

	hash := sha256.New()
	n, err := io.Copy(hash, io.NewSectionReader(src, 0, size))
	if err != nil {
		return err
	}
	if n != size {
		return io.ErrUnexpectedEOF
	}
	r.digest = hash.Sum(nil)
	r.archive = io.NewSectionReader(src, 0, size)
	return nil
}
