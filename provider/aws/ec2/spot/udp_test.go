/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/mikeb26/spotsh/vpn"
)

const vpnTestHost = "192.0.2.26"

func vpnTestDescription(state, host, tags string) string {
	return fmt.Sprintf(`<item><instanceId>i-vpn</instanceId><instanceState><name>%s</name></instanceState>
		<ipAddress>%s</ipAddress><groupSet><item><groupId>sg-vpn</groupId></item></groupSet>
		<tagSet><item><key>spotsh.user</key><value>ec2-user</value></item>%s</tagSet></item>`, state, host, tags)
}

func TestSpotPrepareUDPOffline(t *testing.T) {
	const alternatePort = 55042
	for _, tc := range []struct {
		name         string
		port         uint16
		existingPort uint16
		osTag        string
		pending      bool
	}{
		{
			name: "wait for address and add rule for requested port",
			port: alternatePort, existingPort: vpn.WireGuardPort, pending: true,
			osTag: "<item><key>spotsh.os</key><value>ubuntu24.04</value></item>",
		},
		{name: "reuse rule on requested port", port: alternatePort, existingPort: alternatePort},
		{name: "WireGuard port", port: vpn.WireGuardPort},
	} {
		t.Run(tc.name, func(t *testing.T) {
			port := strconv.Itoa(int(tc.port))
			var permission string
			if tc.existingPort != 0 {
				permission = fmt.Sprintf(`<item><ipProtocol>udp</ipProtocol><fromPort>%d</fromPort><toPort>%d</toPort>
					<ipRanges><item><cidrIp>198.51.100.0/24</cidrIp></item></ipRanges></item>`, tc.existingPort, tc.existingPort)
			}
			var mu sync.Mutex
			var actions []string
			spotTestAWS(t, spotTestEast, func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				action := r.Form.Get("Action")
				actions = append(actions, action)
				switch action {
				case "DescribeInstances":
					if r.Form.Get("Filter.2.Value.1") != "i-vpn" {
						t.Errorf("unexpected instance lookup %v", r.Form)
					}
					if tc.pending && len(actions) == 1 {
						writeInstanceTestPage(w, vpnTestDescription("pending", "", tc.osTag), "")
						return
					}
					writeInstanceTestPage(w, vpnTestDescription("running", vpnTestHost, tc.osTag), "")
				case "DescribeSecurityGroups":
					if r.Form.Get("GroupId.1") != "sg-vpn" {
						t.Errorf("unexpected security group lookup %v", r.Form)
					}
					fmt.Fprintf(w, `<DescribeSecurityGroupsResponse><securityGroupInfo><item><groupId>sg-vpn</groupId>
						<ipPermissions>%s</ipPermissions></item></securityGroupInfo></DescribeSecurityGroupsResponse>`, permission)
				case "AuthorizeSecurityGroupIngress":
					for field, want := range map[string]string{
						"GroupId": "sg-vpn", "IpPermissions.1.IpProtocol": "udp",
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
			ctx := t.Context()
			cfg, err := regionalConfig(ctx, spotTestWest)
			if err != nil {
				t.Fatal(err)
			}
			inst := &instance{cfg: cfg, description: types.Instance{InstanceId: aws.String("i-vpn")}}
			endpoint, err := inst.prepareUDP(ctx, tc.port, func(context.Context) (string, error) {
				return "198.51.100.7\n", nil
			}, time.Millisecond)
			wantEndpoint := vpnTestHost + ":" + port
			wantActions := []string{"DescribeInstances"}
			if tc.pending {
				wantActions = append(wantActions, "DescribeInstances")
			}
			wantActions = append(wantActions, "DescribeSecurityGroups")
			if tc.existingPort != tc.port {
				wantActions = append(wantActions, "AuthorizeSecurityGroupIngress")
			}
			if endpoint != wantEndpoint || err != nil {
				t.Errorf("UDP preparation = %q, %v, want %q and nil", endpoint, err, wantEndpoint)
			}
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(actions, wantActions) {
				t.Errorf("AWS operations = %v, want %v", actions, wantActions)
			}
		})
	}
}

func TestSpotPrepareUDPCancellationOffline(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	spotTestAWS(t, spotTestEast, func(w http.ResponseWriter, r *http.Request) {
		if r.Form.Get("Action") != "DescribeInstances" {
			t.Errorf("unexpected AWS operation %v", r.Form)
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
	cfg, err := regionalConfig(t.Context(), spotTestWest)
	if err != nil {
		t.Fatal(err)
	}
	inst := &instance{cfg: cfg, description: types.Instance{InstanceId: aws.String("i-vpn")}}
	if endpoint, err := inst.PrepareUDP(ctx, 55042); endpoint != "" || !errors.Is(err, context.Canceled) {
		t.Errorf("UDP preparation = %q, %v, want an empty endpoint and context cancellation", endpoint, err)
	}
}
