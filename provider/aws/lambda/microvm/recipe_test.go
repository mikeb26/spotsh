/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/mikeb26/spotsh/provider/aws/lambda/microvm/internal/ports"
)

func TestBundledGuestRecipe(t *testing.T) {
	r, err := defaultRecipe()
	if err != nil {
		t.Fatal(err)
	}
	source, err := sourceArchive()
	if err != nil {
		t.Fatal(err)
	}
	// Switching installation methods must find the same tagged image.
	identity := sha256.Sum256(source)
	if r.version != fmt.Sprintf("v2-%x", identity) || r.name != fmt.Sprintf("spotsh-al2023-v2-%x", identity[:8]) {
		t.Fatalf("unexpected recipe identity %s %s", r.name, r.version)
	}
	t.Logf("recipe identity %s %s", r.name, r.version)
	data, err := io.ReadAll(r.archive)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data)
	if !bytes.Equal(r.digest, digest[:]) {
		t.Fatal("recipe digest does not match the upload bytes")
	}
	z, err := zip.NewReader(r.archive, r.archive.Size())
	if err != nil {
		t.Fatal(err)
	}
	dockerfile, err := fs.ReadFile(z, "Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		"COPY sudo.sh /usr/bin/sudo",
		"RUN chmod 0755 /usr/bin/sudo",
		fmt.Sprintf("ARG BRIDGE_PORT=%d", ports.Bridge),
		fmt.Sprintf("ARG HOOK_PORT=%d", ports.Hooks),
		"EXPOSE ${BRIDGE_PORT} ${HOOK_PORT}",
	} {
		if !strings.Contains(string(dockerfile), "\n"+line+"\n") {
			t.Errorf("guest Dockerfile missing %q", line)
		}
	}
	config, err := fs.ReadFile(z, "sshd_config")
	if err != nil || string(config) != sshdConfig {
		t.Fatal("archive has the wrong sshd configuration", err)
	}
	checkSudoWarning(t, z)
	if prebuiltArchive == "" {
		if !bytes.Equal(r.digest, identity[:]) || !bytes.Contains(dockerfile, []byte("COPY --from=build /microvm-guest /usr/local/bin/microvm-guest")) {
			t.Fatal("expected the source build context")
		}
		return
	}
	if string(dockerfile) != strings.ReplaceAll(guestRuntime, "@GUEST@", "microvm-guest") || len(z.File) != 4 {
		t.Fatal("expected the prebuilt guest context")
	}
	info, err := fs.Stat(z, "microvm-guest")
	if err != nil || info.Mode()&0111 == 0 {
		t.Fatal("guest command must be executable", err)
	}
	binary, err := fs.ReadFile(z, "microvm-guest")
	if err != nil {
		t.Fatal(err)
	}
	exe, err := elf.NewFile(bytes.NewReader(binary))
	if err != nil || exe.Machine != elf.EM_AARCH64 || exe.Class != elf.ELFCLASS64 {
		t.Fatal("expected a Linux ARM64 guest", err)
	}
	for _, program := range exe.Progs {
		if program.Type == elf.PT_INTERP || program.Type == elf.PT_DYNAMIC {
			t.Fatal("expected a static guest executable")
		}
	}
}

func checkSudoWarning(t *testing.T, archive fs.FS) {
	t.Helper()
	script, err := fs.ReadFile(archive, "sudo.sh")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cmd := exec.Command("sh", "-s", "--", "touch", "ran")
	cmd.Dir = dir
	cmd.Stdin = bytes.NewReader(script)
	stdout, err := cmd.Output()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Fatalf("expected sudo to exit with status 1, got %v", err)
	}
	if len(stdout) != 0 || !bytes.Contains(exit.Stderr, []byte("spotsh --backend aws/lambda/microvm ssh --user root")) {
		t.Fatalf("expected root login instructions on stderr, got stdout %q and stderr %q", stdout, exit.Stderr)
	}
	if _, err := fs.Stat(os.DirFS(dir), "ran"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("sudo must never run its arguments", err)
	}
}

func TestGuestSourceContext(t *testing.T) {
	data, err := sourceArchive()
	if err != nil {
		t.Fatal(err)
	}
	again, err := sourceArchive()
	if err != nil || !bytes.Equal(data, again) {
		t.Fatal("source archive is not reproducible", err)
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	root := os.DirFS("../../../..")
	paths, err := fs.Glob(root, "provider/aws/lambda/microvm/cmd/microvm-guest/*.go")
	if err != nil {
		t.Fatal(err)
	}
	inputs := map[string]string{
		"go.mod":      "go.mod",
		"go.sum":      "go.sum",
		"compile.sh":  "provider/aws/lambda/microvm/image/compile.sh",
		"sshd_config": "provider/aws/lambda/microvm/image/sshd_config",
		"sudo.sh":     "provider/aws/lambda/microvm/image/sudo.sh",
	}
	for _, path := range append(paths, "provider/aws/lambda/microvm/internal/ports/ports.go") {
		if !strings.HasSuffix(path, "_test.go") {
			inputs[path] = path
		}
	}
	if len(z.File) != len(inputs)+1 { // plus the assembled Dockerfile
		t.Fatalf("source archive has %d entries, want %d", len(z.File), len(inputs)+1)
	}
	for name, path := range inputs {
		want, err := fs.ReadFile(root, path)
		if err != nil {
			t.Fatal(err)
		}
		got, err := fs.ReadFile(z, name)
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("source context does not match %s: %v", path, err)
		}
	}
}

func TestRejectInvalidArchive(t *testing.T) {
	if _, err := readRecipe("custom", strings.NewReader("invalid zip"), 11); !errors.Is(err, zip.ErrFormat) {
		t.Fatal("accepted an invalid build context")
	}
	nested := testRecipeArchive(t, "nested/Dockerfile")
	if _, err := readRecipe("custom", bytes.NewReader(nested), int64(len(nested))); !errors.Is(err, errMissingImageDockerfile) {
		t.Fatalf("nested Dockerfile: %v", err)
	}
	duplicate := testRecipeArchive(t, "Dockerfile", "Dockerfile")
	if _, err := readRecipe("custom", bytes.NewReader(duplicate), int64(len(duplicate))); !errors.Is(err, errInvalidImageDockerfile) {
		t.Fatalf("duplicate Dockerfile: %v", err)
	}
}

func TestCustomRecipe(t *testing.T) {
	archive := testRecipeArchive(t, "Dockerfile")
	r, err := readRecipe("custom", bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(archive)
	if !bytes.Equal(r.digest, digest[:]) || r.version != fmt.Sprintf("v2-%x", digest) ||
		r.name != fmt.Sprintf("custom-v2-%x", digest[:8]) {
		t.Fatal("custom recipe must use the archive digest for its identity")
	}
}

func testRecipeArchive(t *testing.T, paths ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, path := range paths {
		f, err := w.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(f, "FROM scratch\n"); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
