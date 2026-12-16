/* Copyright © 2022-2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/mikeb26/spotsh/internal/config"
	"github.com/mikeb26/spotsh/provider/aws/ec2/spot"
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

type cancellingHTTPClient struct{}

func (cancellingHTTPClient) Do(req *http.Request) (*http.Response, error) {
	<-req.Context().Done()
	return nil, req.Context().Err()
}

func TestVpnTagUpdateHonorsContext(t *testing.T) {
	cfg := aws.Config{Region: "us-east-1", Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
		return aws.Credentials{AccessKeyID: "test", SecretAccessKey: "test"}, nil
	}), HTTPClient: cancellingHTTPClient{}}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	err := spot.UpdateTagContext(ctx, cfg, "i-test", "test", "true")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded, got %v", err)
	}
}

type vpnTagHTTPClient func(*http.Request) (*http.Response, error)

func (client vpnTagHTTPClient) Do(req *http.Request) (*http.Response, error) {
	return client(req)
}

func TestStartVpnRestoresLocalRoutingWhenTagWriteFails(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	t.Setenv("VPN_TEST_STATE", dir)
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")

	configDir, err := config.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "wg.public.key"), []byte("test-client-public-key\n"), 0444); err != nil {
		t.Fatal(err)
	}
	for name, script := range map[string]string{
		"ssh": `#!/bin/bash
while [[ "$#" -gt 0 && "$1" != -- ]]; do shift; done
[[ "$#" -ge 2 ]] || exit 1
shift 2
case "$*" in
    'cat /etc/os-release') printf 'ID=amzn\nVERSION_ID=2023\n' ;;
    'mkdir -p vpn'|'chmod 755 vpn/setupVpnServer.sh'|'cd vpn; ./setupVpnServer.sh test-client-public-key vpn.server.key.public')
        exit 0 ;;
    'cat >vpn/setupVpnServer.sh')
        cat >/dev/null ;;
    'cat vpn/vpn.server.key.public')
        echo test-server-public-key ;;
    *)
        exit 1 ;;
esac
`,
		"ping": "#!/bin/bash\nexit 0\n",
		"sudo": `#!/bin/bash
cd "$VPN_TEST_STATE" || exit 1
case "$*" in
    '-v'|'ip addr add '*|'ip link set wg0 up'|'wg set wg0 '*) exit 0 ;;
    'wg show wg0 latest-handshakes') echo 'test-server-public-key 123' ;;
    'wg show wg0 fwmark') echo '0x4d2' ;;
    'ip link show wg0') [[ -e interface ]] ;;
    'ip link add dev wg0 type wireguard') touch interface ;;
    'ip route add default dev wg0 table 2468') touch route ;;
    'ip rule add not fwmark 1234 table 2468') touch vpn-rule ;;
    'ip rule add table main suppress_prefixlength 0') touch main-rule ;;
    'ip -4 rule show')
        if [[ -e main-rule ]]; then echo '100: from all lookup main suppress_prefixlength 0'; fi
        if [[ -e vpn-rule ]]; then echo '200: not from all fwmark 0x4d2 lookup 2468'; fi ;;
    'ip rule delete table main suppress_prefixlength 0') rm main-rule ;;
    'ip rule delete not fwmark 1234 table 2468') rm vpn-rule ;;
    'ip link delete wg0') rm interface route ;;
    *) exit 1 ;;
esac
`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}

	routing := []string{"interface", "route", "vpn-rule", "main-rule"}
	tagError := errors.New("mock tag write failure")
	cfg := aws.Config{
		Region:           "us-east-1",
		BaseEndpoint:     aws.String("http://127.0.0.1"),
		RetryMaxAttempts: 1,
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: "test", SecretAccessKey: "test"}, nil
		}),
		HTTPClient: vpnTagHTTPClient(func(req *http.Request) (*http.Response, error) {
			if err := req.ParseForm(); err != nil {
				t.Fatal(err)
			}
			for key, want := range map[string]string{
				"Action":       "CreateTags",
				"ResourceId.1": "i-test",
				"Tag.1.Key":    "spotsh.vpn",
				"Tag.1.Value":  "true",
			} {
				if got := req.Form.Get(key); got != want {
					t.Errorf("%s = %q, want %q", key, got, want)
				}
			}
			for _, name := range routing {
				if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
					t.Errorf("%s was missing at tag write: %v", name, err)
				}
			}
			return nil, tagError
		}),
	}
	target := &spot.LaunchEc2SpotResult{
		InstanceId:   "i-test",
		User:         "ec2-user",
		PublicIp:     "192.0.2.5",
		LocalKeyFile: "mock-ssh-key",
	}

	err = startVpn(cfg, target, false)
	if !errors.Is(err, tagError) || !strings.Contains(err.Error(), "local VPN stopped") {
		t.Fatalf("expected failed tag write with successful local cleanup, got %v", err)
	}
	for _, name := range routing {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s still present after rollback: %v", name, err)
		}
	}
}
