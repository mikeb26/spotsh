/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"io"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"github.com/mikeb26/spotsh"
)

//go:embed image/Dockerfile.build
var guestBuilder string

//go:embed image/Dockerfile.tmpl
var guestRuntime string

//go:embed image/compile.sh
var guestCompiler string

//go:embed image/sshd_config
var sshdConfig string

//go:embed image/sudo.sh
var sudoWarning string

func sourceArchive() ([]byte, error) {
	files := map[string]string{
		"Dockerfile":  guestBuilder + "\n" + strings.ReplaceAll(guestRuntime, "@GUEST@", "--from=build /microvm-guest"),
		"compile.sh":  guestCompiler,
		"sshd_config": sshdConfig,
		"sudo.sh":     sudoWarning,
	}
	sources := spotsh.MicroVMGuestSource()
	paths, err := fs.Glob(sources, "provider/aws/lambda/microvm/cmd/microvm-guest/*.go")
	if err != nil {
		return nil, err
	}
	for _, path := range append(paths, "go.mod", "go.sum", "provider/aws/lambda/microvm/internal/ports/ports.go") {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		data, err := fs.ReadFile(sources, path)
		if err != nil {
			return nil, err
		}
		files[path] = string(data)
	}

	// The source archive also identifies the image. Fixed file order and stored
	// entries keep its digest independent of timestamps and compression versions.
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		f, err := w.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			return nil, err
		}
		if _, err := io.WriteString(f, files[name]); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func defaultRecipe() (imageRecipe, error) {
	src, err := sourceArchive()
	if err != nil {
		return imageRecipe{}, err
	}
	r, err := readRecipe("spotsh-al2023", bytes.NewReader(src), int64(len(src)))
	if err != nil {
		return imageRecipe{}, err
	}
	// Both builds look up the same image. Only the bytes uploaded to S3 differ.
	if prebuiltArchive != "" {
		err = r.setArchive(strings.NewReader(prebuiltArchive), int64(len(prebuiltArchive)))
	}
	return r, err
}
