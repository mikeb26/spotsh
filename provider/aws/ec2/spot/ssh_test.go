/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import (
	"context"
	"crypto/ed25519"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	cryptossh "golang.org/x/crypto/ssh"

	"github.com/mikeb26/spotsh/ssh"
)

const sshTestHost = "192.0.2.22"

func sshTestDescription(state, host, tags string) string {
	return fmt.Sprintf(`<item><instanceId>i-ssh</instanceId><instanceState><name>%s</name></instanceState>
		<ipAddress>%s</ipAddress><keyName>shell-key</keyName><groupSet><item><groupId>sg-ssh</groupId></item></groupSet>
		<tagSet>%s</tagSet></item>`, state, host, tags)
}

const sshTestUserTag = "<item><key>spotsh.user</key><value>shell-user</value></item>"

func sshTestKey(t *testing.T) (string, []byte) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	key, err := cryptossh.NewPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	privateKey, err := cryptossh.MarshalPrivateKey(private, "")
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(cryptossh.MarshalAuthorizedKey(key))), pem.EncodeToMemory(privateKey)
}

func sshTestInstance(t *testing.T) *instance {
	t.Helper()
	cfg, err := regionalConfig(t.Context(), spotTestWest)
	if err != nil {
		t.Fatal(err)
	}
	return &instance{cfg: cfg, description: types.Instance{InstanceId: aws.String("i-ssh")}}
}

func TestSpotPrepareSSHOffline(t *testing.T) {
	publicKey, privateKey := sshTestKey(t)
	_, otherPrivateKey := sshTestKey(t)
	timeout := os.ErrDeadlineExceeded
	for _, tc := range []struct {
		name                string
		descriptions        []string
		missingKey          bool
		skipKeyLookup       bool
		probeErrors         []error
		existingRule        string
		wantError           string
		wantChecks, wantAdd int
	}{
		{name: "success"},
		{
			name: "tag and address become visible",
			descriptions: []string{
				sshTestDescription("pending", sshTestHost, ""),
				sshTestDescription("pending", "", sshTestUserTag),
				sshTestDescription("running", sshTestHost, sshTestUserTag),
			},
		},
		{name: "key unavailable", missingKey: true, wantError: "could not find local SSH key"},
		{name: "refusal leaves ingress alone", probeErrors: []error{syscall.ECONNREFUSED}, wantError: "failed to open SSH port"},
		{name: "timeout adds ingress and retries", probeErrors: []error{timeout}, wantChecks: 1, wantAdd: 1},
		{
			name:        "timeout with covered ingress retries",
			probeErrors: []error{timeout}, wantChecks: 1,
			existingRule: fmt.Sprintf(`<item><ipProtocol>tcp</ipProtocol><fromPort>%[1]d</fromPort><toPort>%[1]d</toPort><ipRanges>
				<item><cidrIp>198.51.100.0/24</cidrIp></item></ipRanges></item>`, ssh.DefaultPort),
		},
		{
			name:        "still unreachable after ingress",
			probeErrors: []error{timeout, timeout}, wantChecks: 1, wantAdd: 1, wantError: "failed to open SSH port",
		},
		{
			name:         "instance terminated",
			descriptions: []string{sshTestDescription("terminated", "", sshTestUserTag)}, skipKeyLookup: true,
			wantError: "is terminated",
		},
		{
			name:         "no reported state",
			descriptions: []string{sshTestDescription("", sshTestHost, sshTestUserTag)}, skipKeyLookup: true,
			wantError: "has no reported state",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			descriptions := tc.descriptions
			if len(descriptions) == 0 {
				descriptions = []string{sshTestDescription("running", sshTestHost, sshTestUserTag)}
			}
			var mu sync.Mutex
			var actions []string
			reads := 0
			spotTestAWS(t, spotTestEast, func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				action := r.Form.Get("Action")
				actions = append(actions, action)
				if !strings.Contains(r.Header.Get("Authorization"), "/us-west-2/ec2/") {
					t.Error("expected request signed for the instance region us-west-2")
				}
				switch action {
				case "DescribeInstances":
					if r.Form.Get("Filter.1.Value.1") != "spotsh.user" ||
						r.Form.Get("Filter.2.Name") != "instance-id" || r.Form.Get("Filter.2.Value.1") != "i-ssh" {
						t.Errorf("expected the managed instance filter for i-ssh, got %v", r.Form)
					}
					if reads >= len(descriptions) {
						t.Error("extra DescribeInstances call")
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					writeInstanceTestPage(w, descriptions[reads], "")
					reads++
				case "DescribeKeyPairs":
					if r.Form.Get("IncludePublicKey") != "true" {
						t.Error("expected EC2 public key material for local matching")
					}
					fmt.Fprintf(w, `<DescribeKeyPairsResponse><keySet><item><keyPairId>key-ssh</keyPairId>
						<keyName>shell-key</keyName><publicKey>%s</publicKey></item></keySet></DescribeKeyPairsResponse>`, publicKey)
				case "DescribeSecurityGroups":
					if r.Form.Get("GroupId.1") != "sg-ssh" {
						t.Errorf("requested security group: %v", r.Form)
					}
					fmt.Fprintf(w, `<DescribeSecurityGroupsResponse><securityGroupInfo><item><groupId>sg-ssh</groupId>
						<ipPermissions>%s</ipPermissions></item></securityGroupInfo></DescribeSecurityGroupsResponse>`, tc.existingRule)
				case "AuthorizeSecurityGroupIngress":
					port := fmt.Sprint(ssh.DefaultPort)
					for field, want := range map[string]string{
						"GroupId": "sg-ssh", "IpPermissions.1.IpProtocol": "tcp",
						"IpPermissions.1.FromPort": port, "IpPermissions.1.ToPort": port,
						"IpPermissions.1.IpRanges.1.CidrIp": "198.51.100.7/32",
					} {
						if got := r.Form.Get(field); got != want {
							t.Errorf("authorize %s = %q, want %q", field, got, want)
						}
					}
					fmt.Fprint(w, `<AuthorizeSecurityGroupIngressResponse><return>true</return></AuthorizeSecurityGroupIngressResponse>`)
				default:
					t.Errorf("unexpected AWS operation %q", action)
					w.WriteHeader(http.StatusBadRequest)
				}
			})
			keyDir := filepath.Join(os.Getenv("HOME"), ".ssh")
			if err := os.Mkdir(keyDir, 0700); err != nil {
				t.Fatal(err)
			}
			keyPath := filepath.Join(keyDir, "local identity")
			key := privateKey
			if tc.missingKey {
				key = otherPrivateKey
			}
			if err := os.WriteFile(keyPath, key, 0400); err != nil {
				t.Fatal(err)
			}

			probes, ipChecks := 0, 0
			dest, err := sshTestInstance(t).prepareSSH(t.Context(), sshReadiness{
				progress: io.Discard,
				probe: func(_ context.Context, dest ssh.Destination, _ io.Writer) (bool, error) {
					if dest.Host != sshTestHost || dest.Port != 0 {
						t.Errorf("unexpected probe destination: %+v", dest)
					}
					probes++
					if probes <= len(tc.probeErrors) {
						err := tc.probeErrors[probes-1]
						return err == timeout, err
					}
					return false, nil
				},
				externalIP: func(context.Context) (string, error) {
					ipChecks++
					return "198.51.100.7\n", nil
				},
			})
			wantProbes := len(tc.probeErrors)
			wantActions := slices.Repeat([]string{"DescribeInstances"}, len(descriptions))
			if !tc.skipKeyLookup {
				wantActions = append(wantActions, "DescribeKeyPairs")
			}
			if tc.wantChecks > 0 {
				wantActions = append(wantActions, "DescribeSecurityGroups")
			}
			if tc.wantAdd > 0 {
				wantActions = append(wantActions, "AuthorizeSecurityGroupIngress")
			}
			if tc.wantError == "" {
				wantProbes++
				want := ssh.Destination{Host: sshTestHost, User: "shell-user", IdentityFile: keyPath,
					Options: []string{"StrictHostKeyChecking=no", "UserKnownHostsFile=/dev/null"}}
				if err != nil || !reflect.DeepEqual(dest, want) {
					t.Errorf("PrepareSSH = %+v, %v, want %+v and nil", dest, err, want)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Errorf("PrepareSSH error = %v, want %q", err, tc.wantError)
			}
			if probes != wantProbes || ipChecks != tc.wantChecks {
				t.Errorf("probe count = %d, IP checks = %d, want %d, %d", probes, ipChecks, wantProbes, tc.wantChecks)
			}
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(actions, wantActions) {
				t.Errorf("EC2 calls = %v, want %v", actions, wantActions)
			}
		})
	}
}

func TestSpotPrepareSSHCancellationOffline(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	spotTestAWS(t, spotTestEast, func(w http.ResponseWriter, r *http.Request) {
		if r.Form.Get("Action") != "DescribeInstances" {
			t.Errorf("unexpected EC2 request %v", r.Form)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		cancel()
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
			t.Error("EC2 request was not canceled")
		}
	})
	_, err := sshTestInstance(t).prepareSSH(ctx, sshReadiness{
		progress: io.Discard,
		probe: func(context.Context, ssh.Destination, io.Writer) (bool, error) {
			t.Fatal("canceled preparation attempted probing")
			return false, nil
		},
		externalIP: func(context.Context) (string, error) {
			t.Fatal("canceled preparation attempted IP discovery")
			return "", nil
		},
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("PrepareSSH error = %v, want context cancellation", err)
	}
}
