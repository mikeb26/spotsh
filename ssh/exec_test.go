/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package ssh_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mikeb26/spotsh/ssh"
)

func TestOpenSSHHandoff(t *testing.T) {
	testBinary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		mode, client string
		args         []string
	}{
		{"bare", "ssh", []string{"--", "ec2-user@192.0.2.22"}},
		{"ssh", "ssh", []string{"--", "ec2-user@192.0.2.22", "uname", "-a"}},
		{"scp", "scp", []string{"-rp", "ec2-user@192.0.2.22:/tmp/ec2-user@192.0.2.22", "./copy"}},
	} {
		t.Run(tt.mode, func(t *testing.T) {
			dir := t.TempDir()
			script := `#!/bin/sh
IFS= read -r input
printf '%s\0' "$SPOTSH_TEST_ENV" "$input" "$@" > "$SPOTSH_TEST_ARGV"
printf 'client stdout\n'
printf 'client stderr\n' >&2
exit 37
`
			if err := os.WriteFile(filepath.Join(dir, tt.client), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir)
			t.Setenv("SPOTSH_TEST_HANDOFF", tt.mode)
			t.Setenv("SPOTSH_TEST_ENV", "inherited")
			record := filepath.Join(dir, "argv")
			t.Setenv("SPOTSH_TEST_ARGV", record)
			cmd := exec.CommandContext(t.Context(), testBinary, "-test.run=^TestOpenSSHHandoffChild$")
			cmd.Stdin = strings.NewReader("from terminal\n")
			output, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 37 {
				t.Fatalf("%s exit = %v, want status 37 (output: %s)", tt.client, err, output)
			}
			if !strings.Contains(string(output), "client stdout\n") || !strings.Contains(string(output), "client stderr\n") {
				t.Fatalf("%s output = %q", tt.client, output)
			}
			want := append([]string{"inherited", "from terminal", "-o", "ConnectTimeout=5", "-i", "/keys/test identity",
				"-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null"}, tt.args...)
			data, err := os.ReadFile(record)
			if err != nil || string(data) != strings.Join(want, "\x00")+"\x00" {
				t.Fatalf("%s recorded %q, %v\nwant %q", tt.client, data, err, want)
			}
		})
	}
}

func TestOpenSSHHandoffChild(t *testing.T) {
	mode := os.Getenv("SPOTSH_TEST_HANDOFF")
	if mode == "" {
		return
	}
	dest := ssh.Destination{
		Host: "192.0.2.22", User: "ec2-user", IdentityFile: "/keys/test identity",
		Options: []string{"StrictHostKeyChecking=no", "UserKnownHostsFile=/dev/null"},
	}
	var err error
	switch mode {
	case "bare":
		err = ssh.Exec(dest, nil, os.Stderr)
	case "ssh":
		err = ssh.Exec(dest, []string{"uname", "-a"}, os.Stderr)
	case "scp":
		err = ssh.ExecSCP(dest, []string{"-rp", "{s}:/tmp/{s}", "./copy"}, os.Stdout)
	default:
		t.Fatalf("unknown handoff mode %q", mode)
	}
	t.Fatalf("%s returned from terminal handoff: %v", mode, err)
}
