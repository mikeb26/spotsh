/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package vpn

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mikeb26/spotsh/ssh"
)

func TestStartWithSeparateSSHDestinationAndUDPEndpoint(t *testing.T) {
	configDir := t.TempDir()
	bin := mockVpnCommands(t, t.TempDir())
	sshLog := filepath.Join(configDir, "ssh.log")
	wgLog := filepath.Join(configDir, "wg.log")
	uploaded := filepath.Join(configDir, "uploaded")
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("SSH_LOG", sshLog)
	t.Setenv("CALL_LOG", wgLog)
	t.Setenv("UPLOADED", uploaded)
	t.Setenv("SCENARIO", "success")

	sshClient := `#!/bin/bash
printf '%s\n' "$@" "" >> "$SSH_LOG"
while [[ "$#" -gt 0 && "$1" != -- ]]; do shift; done
[[ "$#" -ge 2 ]] || exit 1
shift 2
case "$*" in
    'cat /etc/os-release') printf 'ID=amzn\nVERSION_ID=2023\n' ;;
    'mkdir -p vpn'|'chmod 755 vpn/setupVpnServer.sh'|'cd vpn; ./setupVpnServer.sh -v test-public-key vpn.server.key.public')
        exit 0 ;;
    'cat >vpn/setupVpnServer.sh')
        cat > "$UPLOADED" ;;
    'cat vpn/vpn.server.key.public')
        printf 'test-server-public-key\nunused second line\n' ;;
    *)
        exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte(sshClient), 0700); err != nil {
		t.Fatal(err)
	}

	if err := SetupClientKeys(configDir); err != nil {
		t.Fatal(err)
	}
	for name, mode := range map[string]os.FileMode{clientPrivKeyFile: 0400, clientPubKeyFile: 0444} {
		info, err := os.Stat(filepath.Join(configDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != mode {
			t.Errorf("%s mode = %o, want %o", name, got, mode)
		}
	}

	const alternateSSHPort = 2222
	const alternateUDPPort = 26027
	dest := ssh.Destination{
		Host:         "ssh.example.test",
		User:         "guest",
		Port:         alternateSSHPort,
		IdentityFile: "ssh identity file",
		Options:      []string{"StrictHostKeyChecking=accept-new"},
	}
	endpoint := fmt.Sprintf("198.51.100.8:%d", alternateUDPPort)
	if err := Start(context.Background(), configDir, dest, endpoint, true); err != nil {
		t.Fatal(err)
	}

	prefix := fmt.Sprintf("-o\nConnectTimeout=5\n-i\nssh identity file\n-p\n%d\n-o\nStrictHostKeyChecking=accept-new\n--\nguest@ssh.example.test\n", alternateSSHPort)
	var want strings.Builder
	for _, remote := range []string{
		"cat\n/etc/os-release",
		"mkdir\n-p\nvpn",
		"cat\n>vpn/setupVpnServer.sh",
		"chmod\n755\nvpn/setupVpnServer.sh",
		"cd vpn;\n./setupVpnServer.sh\n-v\ntest-public-key\nvpn.server.key.public",
		"cat\nvpn/vpn.server.key.public",
	} {
		want.WriteString(prefix + remote + "\n\n")
	}
	calls, err := os.ReadFile(sshLog)
	if err != nil {
		t.Fatal(err)
	}
	if string(calls) != want.String() {
		t.Errorf("SSH calls = %q, want %q", calls, want.String())
	}
	script, err := os.ReadFile(uploaded)
	if err != nil {
		t.Fatal(err)
	}
	if string(script) != setupVpnServerText {
		t.Error("SSH did not upload the embedded server script")
	}
	wgCalls, err := os.ReadFile(wgLog)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(wgCalls), "wg endpoint "+endpoint+"\n") {
		t.Errorf("WireGuard did not receive endpoint %s: %s", endpoint, wgCalls)
	}
}
