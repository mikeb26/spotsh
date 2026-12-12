/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package ssh

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const alternateSSHPort = 2222

func TestClientArgs(t *testing.T) {
	dest := Destination{
		Host: "shell-alias", User: "tester", Port: alternateSSHPort, IdentityFile: "/keys/my identity",
		Options: []string{"BatchMode=yes", "StrictHostKeyChecking=accept-new"},
	}
	remoteArgs := []string{"uname", "-a"}
	port := strconv.Itoa(alternateSSHPort)
	wantSSH := []string{"-o", "ConnectTimeout=5", "-i", "/keys/my identity", "-p", port,
		"-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=accept-new", "--", "tester@shell-alias", "uname", "-a"}
	if got := sshArgs(dest, remoteArgs); !slices.Equal(got, wantSSH) {
		t.Errorf("SSH argv = %q, want %q", got, wantSSH)
	}
	files := []string{"-rp", "{s}:/tmp/{s}", "./copy", "{s}:/tmp"}
	wantSCP := []string{"-o", "ConnectTimeout=5", "-i", "/keys/my identity", "-P", port,
		"-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=accept-new", "-rp", "tester@shell-alias:/tmp/tester@shell-alias", "./copy", "tester@shell-alias:/tmp"}
	if got := scpArgs(dest, files); !slices.Equal(got, wantSCP) {
		t.Errorf("SCP argv = %q, want %q", got, wantSCP)
	}
	if files[1] != "{s}:/tmp/{s}" {
		t.Errorf("SCP changed caller's arguments to %q", files)
	}
	wantAlias := []string{"-o", "ConnectTimeout=5", "--", "my-alias"}
	if got := sshArgs(Destination{Host: "my-alias"}, nil); !slices.Equal(got, wantAlias) {
		t.Errorf("SSH alias argv = %q, want %q", got, wantAlias)
	}
}

func TestCommandContext(t *testing.T) {
	dir := t.TempDir()
	client := filepath.Join(dir, "ssh")
	script := `#!/bin/sh
IFS= read -r input
printf '%s\n' "$input"
printf '%s\n' "$SPOTSH_TEST_ENV" >&2
exit 23
`
	if err := os.WriteFile(client, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("SPOTSH_TEST_ENV", "inherited")
	dest := Destination{Host: "shell-alias"}
	cmd := CommandContext(t.Context(), dest, "remote-command")
	if cmd.Path != client || !slices.Equal(cmd.Args, []string{"ssh", "-o", "ConnectTimeout=5", "--", "shell-alias", "remote-command"}) {
		t.Fatalf("SSH command = %q %q", cmd.Path, cmd.Args)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdin = strings.NewReader("from stdin\n")
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	var exit *exec.ExitError
	if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != 23 {
		t.Fatalf("SSH child exit = %v, want status 23", err)
	}
	if stdout.String() != "from stdin\n" || stderr.String() != "inherited\n" {
		t.Fatalf("stdout = %q, stderr = %q", stdout.String(), stderr.String())
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := CommandContext(ctx, dest).Run(); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled SSH child = %v", err)
	}
}

func TestOpenSSHProxyCommandPreservesArguments(t *testing.T) {
	client, err := exec.LookPath("ssh")
	if err != nil {
		t.Skip("OpenSSH client unavailable")
	}
	dir := t.TempDir()
	helper := filepath.Join(dir, "helper's %h")
	if err := os.WriteFile(helper, []byte("#!/bin/sh\nprintf '%s\\0' \"$@\" > \"$PROXY_ARGS_FILE\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	argsFile := filepath.Join(dir, "args")
	t.Setenv("PROXY_ARGS_FILE", argsFile)
	t.Setenv("SHELL", "/bin/sh")
	words := []string{"", "two words", "a'b", `a"b`, "%h", "%p", "%%", "$HOME", "$(exit 1)"}
	dest := Destination{Host: "shell-alias", Port: alternateSSHPort, ProxyCommand: append([]string{helper}, words...)}
	// The proxy records argv and exits before SSH key exchange.
	cmd := exec.CommandContext(t.Context(), client, append([]string{"-F", "/dev/null"}, sshArgs(dest, nil)...)...)
	output, _ := cmd.CombinedOutput()
	data, err := os.ReadFile(argsFile)
	if err != nil || string(data) != strings.Join(words, "\x00")+"\x00" {
		t.Fatalf("proxy argv = %q, %v (SSH: %s)", data, err, output)
	}
}
