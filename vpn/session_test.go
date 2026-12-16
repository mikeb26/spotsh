/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package vpn

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mikeb26/spotsh/internal/config"
	"github.com/mikeb26/spotsh/ssh"
)

func TestSessionAcrossInvocations(t *testing.T) {
	target := Session{ProviderID: "aws/ec2/spot", Region: "us-east-1", InstanceID: "i-123"}
	switch os.Getenv("SPOTSH_TEST_VPN_INVOCATION") {
	case "start":
		if err := startTestSession(target); err != nil {
			t.Fatal(err)
		}
		return
	case "stop":
		if err := StopSessionFor(target, false); err != nil {
			t.Fatal(err)
		}
		return
	}

	path, link := mockSessionCommands(t)
	run := func(action string) {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestSessionAcrossInvocations$")
		cmd.Env = append(os.Environ(), "SPOTSH_TEST_VPN_INVOCATION="+action)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", action, err, out)
		}
	}

	run("start")
	var saved Session
	if err := config.ReadJSON(path, &saved); err != nil || saved != target {
		t.Fatalf("saved session = %+v, err = %v", saved, err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("session file = %v, err = %v", info, err)
	}
	assertSessionFile(t, link, true)
	run("stop")
	assertSessionFile(t, path, false)
	assertSessionFile(t, link, false)
}

func TestSessionStopsOnlyMatchingInstance(t *testing.T) {
	path, link := mockSessionCommands(t)
	target := Session{ProviderID: "aws/ec2/spot", Region: "us-east-1", InstanceID: "i-123"}
	if err := startTestSession(target); err != nil {
		t.Fatal(err)
	}
	for _, other := range []Session{
		{ProviderID: "aws/lambda/microvm", Region: target.Region, InstanceID: target.InstanceID},
		{ProviderID: target.ProviderID, Region: "us-west-2", InstanceID: target.InstanceID},
		{ProviderID: target.ProviderID, Region: target.Region, InstanceID: "i-456"},
	} {
		if err := StopSessionFor(other, false); err != nil {
			t.Fatal(err)
		}
		assertSessionFile(t, path, true)
		assertSessionFile(t, link, true)
	}
}

func TestSessionRollsBackFailedSave(t *testing.T) {
	path, link := mockSessionCommands(t)
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	target := Session{ProviderID: "aws/ec2/spot", Region: "us-east-1", InstanceID: "i-123"}
	if err := startTestSession(target); err == nil || !strings.Contains(err.Error(), "save VPN session") {
		t.Fatalf("start error = %v", err)
	}
	assertSessionFile(t, link, false)
	calls, err := os.ReadFile(os.Getenv("CALL_LOG"))
	if err != nil {
		t.Fatal(err)
	}
	for _, call := range []string{
		"ip rule add table main suppress_prefixlength 0",
		"ip rule delete table main suppress_prefixlength 0",
		"ip rule delete not fwmark 1234 table 2468",
		"ip link delete wg0",
	} {
		if !strings.Contains(string(calls), call+"\n") {
			t.Errorf("missing %q in calls:\n%s", call, calls)
		}
	}
}

func TestSessionRetainsRecordAfterFailedTeardown(t *testing.T) {
	path, link := mockSessionCommands(t)
	target := Session{ProviderID: "aws/ec2/spot", Region: "us-east-1", InstanceID: "i-123"}
	if err := startTestSession(target); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SCENARIO", "foreign")
	if err := StopSessionFor(target, false); err == nil {
		t.Fatal("matching stop succeeded despite failed teardown")
	}
	var saved Session
	if err := config.ReadJSON(path, &saved); err != nil || saved != target {
		t.Fatalf("saved session = %+v, err = %v", saved, err)
	}
	assertSessionFile(t, link, true)
	t.Setenv("SCENARIO", "success")
	if err := StopSession(false); err != nil {
		t.Fatal(err)
	}
	assertSessionFile(t, path, false)
	assertSessionFile(t, link, false)
}

func TestSessionExplicitStopRecoversWithoutReadableRecord(t *testing.T) {
	for _, record := range []string{"missing", "malformed", "incomplete", "unavailable config"} {
		t.Run(record, func(t *testing.T) {
			path, link := mockSessionCommands(t)
			target := Session{ProviderID: "aws/ec2/spot", Region: "us-east-1", InstanceID: "i-123"}
			if err := os.WriteFile(link, nil, 0600); err != nil {
				t.Fatal(err)
			}
			switch record {
			case "malformed", "incomplete":
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				data := "{"
				if record == "incomplete" {
					data = "{}"
				}
				if err := os.WriteFile(path, []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			case "unavailable config":
				if err := os.WriteFile(filepath.Dir(path), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := StopSessionFor(target, false); (err == nil) != (record == "missing") {
				t.Fatalf("conditional stop error = %v", err)
			}
			assertSessionFile(t, link, true)
			if err := StopSession(false); (err != nil) != (record == "unavailable config") {
				t.Fatalf("explicit stop error = %v", err)
			}
			assertSessionFile(t, link, false)
			if record != "unavailable config" {
				assertSessionFile(t, path, false)
			}
		})
	}
}

func TestSessionChecksGuestOSBeforeChangingRouting(t *testing.T) {
	for _, release := range []string{"ID=ubuntu\nVERSION_ID=24.04", "ID=amzn\nVERSION_ID=2", "unreadable"} {
		t.Run(release, func(t *testing.T) {
			path, link := mockSessionCommands(t)
			t.Setenv("GUEST_RELEASE", release)
			target := Session{ProviderID: "test/backend", Region: "test-region", InstanceID: "test"}
			err := startTestSession(target)
			if release == "unreadable" {
				if err == nil || !strings.Contains(err.Error(), "read VPN server OS") {
					t.Fatalf("start error = %v", err)
				}
			} else if !errors.Is(err, errors.ErrUnsupported) {
				t.Fatalf("start error = %v, want unsupported guest", err)
			}
			assertSessionFile(t, path, false)
			assertSessionFile(t, link, false)
			assertSessionFile(t, os.Getenv("SERVER_SETUP"), false)
		})
	}
}

func mockSessionCommands(t *testing.T) (path, link string) {
	t.Helper()
	dir := t.TempDir()
	bin := mockVpnCommands(t, dir)
	link = filepath.Join(dir, "wg0")
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("CALL_LOG", filepath.Join(dir, "calls"))
	t.Setenv("SCENARIO", "success")
	t.Setenv("VPN_SESSION_LINK", link)
	t.Setenv("GUEST_RELEASE", "NAME=\"Amazon Linux\"\nID=amzn\nVERSION_ID=\"2023\"")
	t.Setenv("SERVER_SETUP", filepath.Join(dir, "server-setup"))
	sshClient := `#!/bin/bash
case "$*" in
    *' cat vpn/vpn.server.key.public') printf 'test-server-public-key\n' ;;
    *' cat /etc/os-release')
        if [[ "$GUEST_RELEASE" == unreadable ]]; then exit 1; fi
        printf '%s\n' "$GUEST_RELEASE" ;;
    *' cat >vpn/setupVpnServer.sh') cat > "$SERVER_SETUP" ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte(sshClient), 0700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "spotsh", sessionFileName), link
}

func startTestSession(target Session) error {
	return StartSession(context.Background(), target, ssh.Destination{Host: "ssh.example.test", User: "guest"}, testWireGuardEndpoint, false)
}

func assertSessionFile(t *testing.T, path string, want bool) {
	t.Helper()
	_, err := os.Stat(path)
	if (want && err != nil) || (!want && !errors.Is(err, os.ErrNotExist)) {
		t.Fatalf("stat %s = %v, want file present = %t", path, err, want)
	}
}
