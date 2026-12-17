/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func TestPrepareMicroVMSSH(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("PATH", "")
	inst := newInstance(nil, testRegion, "mvm-test", "", "")
	if _, err := inst.PrepareSSH(t.Context()); !errors.Is(err, errUnmanagedInstance) {
		t.Fatalf("unmanaged instance: %v", err)
	}
	record := newInstanceRecord(t, inst.ID())
	if _, err := inst.PrepareSSH(t.Context()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing identity: %v", err)
	}
	identity := filepath.Join(record, "identity")
	if err := os.WriteFile(identity, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := inst.PrepareSSH(t.Context()); !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("missing proxy: %v", err)
	}
	dir := t.TempDir()
	helper := writeProxyFixture(t, dir)
	t.Setenv("PATH", dir)
	dst, err := inst.PrepareSSH(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if dst.Host != string(inst.ID()) || dst.User != "ec2-user" || dst.IdentityFile != identity ||
		!slices.Equal(dst.Options, []string{"IdentitiesOnly=yes", "StrictHostKeyChecking=accept-new"}) ||
		!slices.Equal(dst.ProxyCommand, []string{helper, testRegion, string(inst.ID())}) {
		t.Fatalf("unexpected destination: %+v", dst)
	}
}

func writeProxyFixture(t *testing.T, dir string) string {
	t.Helper()
	helper := filepath.Join(dir, ProxyCommand)
	if err := os.WriteFile(helper, []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return helper
}

func TestProxyDiscoveryBesideExecutable(t *testing.T) {
	const expectedPathEnv = "SPOTSH_TEST_EXPECTED_PROXY_PATH"
	if want := os.Getenv(expectedPathEnv); want != "" {
		if got, err := proxyPath(); got != want || err != nil {
			t.Fatalf("proxyPath = %q, %v; want %q", got, err, want)
		}
		return
	}
	dir := t.TempDir()
	client := filepath.Join(dir, "alternative-client")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(client, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(out, in)
	closeErr := out.Close()
	if err := errors.Join(err, closeErr); err != nil {
		t.Fatal(err)
	}
	helper := writeProxyFixture(t, dir)
	cmd := exec.CommandContext(t.Context(), client, "-test.run=^TestProxyDiscoveryBesideExecutable$")
	cmd.Env = append(os.Environ(), fmt.Sprintf("%s=%s", expectedPathEnv, helper), "PATH="+t.TempDir())
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("non-spotsh executable: %v\n%s", err, output)
	}
}
