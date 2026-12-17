/* Copyright © 2022-2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mikeb26/spotsh/internal/config"
	"github.com/mikeb26/spotsh/ssh"
	"github.com/mikeb26/spotsh/vpn"
)

func TestParseVpnArgs(t *testing.T) {
	for _, tt := range []struct {
		args             []string
		instance, action string
		verbose, fail    bool
	}{
		{[]string{"start"}, "", "start", false, false},
		{[]string{"-v", "--instance-id", "i-test", "start"}, "i-test", "start", true, false},
		{[]string{"start", "-v", "--instance-id", "i-test"}, "i-test", "start", true, false},
		{[]string{"--instance-id", "i-test", "STOP", "-v"}, "i-test", "stop", true, false},
		{[]string{"-v", "stop", "-v=false"}, "", "stop", false, false},
		{nil, "", "", false, true},
		{[]string{"-v", "invalid"}, "", "", true, true},
		{[]string{"stop", "extra"}, "", "stop", false, true},
		{[]string{"stop", "--bad"}, "", "stop", false, true},
	} {
		instance, action, verbose, err := parseVpnArgs(tt.args, io.Discard)
		if (err != nil) != tt.fail || instance != tt.instance || action != tt.action || verbose != tt.verbose {
			t.Errorf("%v: got %q %q %v %v", tt.args, instance, action, verbose, err)
		}
	}
}

var testWireGuardEndpoint = fmt.Sprintf("192.0.2.42:%d", vpn.WireGuardPort)

func (i *lifecycleInstance) PrepareUDP(_ context.Context, port uint16) (string, error) {
	i.p.calls = append(i.p.calls, fmt.Sprintf("udp:%s:%d", i.ID(), port))
	return testWireGuardEndpoint, i.udpErr
}

func (i *lifecycleInstance) PrepareSSH(context.Context) (ssh.Destination, error) {
	i.p.calls = append(i.p.calls, "ssh:"+string(i.ID()))
	return ssh.Destination{Host: "ssh.example.test", User: "guest"}, i.sshErr
}

func TestVPNStartOffline(t *testing.T) {
	sshFailed := errors.New("SSH preparation failed")
	for _, tt := range []struct {
		name                    string
		udpErr, sshErr, wantErr error
	}{
		{name: "independent destinations"},
		{name: "unsupported UDP", udpErr: errors.ErrUnsupported, wantErr: errors.ErrUnsupported},
		{name: "SSH failure", sshErr: sshFailed, wantErr: sshFailed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, p, _ := newLifecycleCLI(t)
			path, link, log := mockCLIVPN(t)
			p.instance = &lifecycleInstance{id: "native/path", p: p, udpErr: tt.udpErr, sshErr: tt.sshErr}
			c.checkUpgrade = func() {
				p.calls = append(p.calls, "upgrade")
			}
			err := c.run([]string{"--backend", string(fixtureBackendID), "--region", "hint", "vpn", "start", "--instance-id", "native/path"})
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("vpn start = %v, want %v", err, tt.wantErr)
			}

			want := []string{"resolve:hint", "upgrade", "lookup:fixture-region:native/path", fmt.Sprintf("udp:native/path:%d", vpn.WireGuardPort)}
			if tt.udpErr == nil {
				want = append(want, "ssh:native/path")
			}
			if !slices.Equal(p.calls, want) {
				t.Fatalf("provider calls = %v, want %v", p.calls, want)
			}

			if tt.wantErr != nil {
				for _, file := range []string{path, link, log} {
					if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("%s exists after start failed: %v", file, err)
					}
				}
				return
			}
			wantSession := vpn.Session{ProviderID: fixtureBackendID, Region: "fixture-region", InstanceID: "native/path"}
			var session vpn.Session
			if err := config.ReadJSON(path, &session); err != nil || session != wantSession {
				t.Fatalf("session = %+v, %v, want %+v", session, err, wantSession)
			}
			calls, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			for _, call := range []string{
				"guest@ssh.example.test cat /etc/os-release",
				"guest@ssh.example.test cat >vpn/setupVpnServer.sh",
				"guest@ssh.example.test cat vpn/vpn.server.key.public",
				"endpoint " + testWireGuardEndpoint, "ip rule add table main suppress_prefixlength 0",
			} {
				if !strings.Contains(string(calls), call+"\n") {
					t.Errorf("missing %q in calls:\n%s", call, calls)
				}
			}
		})
	}
}

func TestVPNStopOffline(t *testing.T) {
	for _, record := range []string{"missing", "present"} {
		t.Run(record, func(t *testing.T) {
			c, p, _ := newDispatchCLI(t, `{"DefaultProvider":"unknown/saved"}`)
			path, link, log := mockCLIVPN(t)
			if err := os.WriteFile(link, nil, 0600); err != nil {
				t.Fatal(err)
			}
			if record == "present" {
				file := config.File[vpn.Session]{Path: path}
				if err := file.Save(vpn.Session{ProviderID: fixtureBackendID, Region: "fixture-region", InstanceID: "native/path"}); err != nil {
					t.Fatal(err)
				}
			}
			if err := c.run([]string{"--region", "all", "vpn", "-v", "stop"}); err != nil {
				t.Fatal(err)
			}
			if len(p.regions) != 0 {
				t.Fatalf("offline stop resolved a region: %v", p.regions)
			}
			for _, file := range []string{path, link} {
				if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("%s exists after stop: %v", file, err)
				}
			}
			calls, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			for _, call := range []string{"ip rule delete table main suppress_prefixlength 0", "ip rule delete not fwmark 1234 table 2468", "ip link delete wg0"} {
				if !strings.Contains(string(calls), call+"\n") {
					t.Errorf("missing %q in calls:\n%s", call, calls)
				}
			}
		})
	}
}

func mockCLIVPN(t *testing.T) (path, link, log string) {
	t.Helper()
	dir := t.TempDir()
	path = filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "spotsh", "vpn-session.json")
	link = filepath.Join(dir, "wg0")
	log = filepath.Join(dir, "calls")
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	t.Setenv("SPOTSH_TEST_LINK", link)
	t.Setenv("SPOTSH_TEST_CALLS", log)
	t.Setenv("SPOTSH_TEST_MARK", "0x4d2")
	scripts := map[string]string{
		"sudo": `[[ "$1" == -v ]] || exec "$@"`,
		"ping": "exit 0",
		"ip": `
echo "ip $*" >> "$SPOTSH_TEST_CALLS"
case "$*" in
    'link show wg0') [[ -f "$SPOTSH_TEST_LINK" ]] ;;
    'link add dev wg0 type wireguard') touch "$SPOTSH_TEST_LINK" ;;
    'link delete wg0') rm "$SPOTSH_TEST_LINK" ;;
    '-4 rule show')
        if [[ -f "$SPOTSH_TEST_LINK" ]]; then
            echo '100: from all lookup main suppress_prefixlength 0'
            echo '200: not from all fwmark 0x4d2 lookup 2468'
        fi ;;
esac`,
		"wg": `
case "$*" in
    genkey) echo test-private-key ;;
    pubkey) echo test-client-public-key ;;
    'show wg0 fwmark') echo "$SPOTSH_TEST_MARK" ;;
    'show wg0 latest-handshakes') echo 'test-server-public-key 1' ;;
    'set wg0 peer '*) echo "endpoint $8" >> "$SPOTSH_TEST_CALLS" ;;
esac`,
		"ssh": `
echo "$*" >> "$SPOTSH_TEST_CALLS"
case "$*" in
    *' cat /etc/os-release') printf 'ID=amzn\nVERSION_ID=2023\n' ;;
    *' cat >vpn/setupVpnServer.sh') cat >/dev/null ;;
    *' cat vpn/vpn.server.key.public') echo test-server-public-key ;;
esac`,
	}
	for name, script := range scripts {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/bash\n"+script+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	return path, link, log
}
