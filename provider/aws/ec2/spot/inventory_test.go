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
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/aws/smithy-go"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider"
)

func TestSpotInventoryBatchOffline(t *testing.T) {
	publicKey, privateKey := sshTestKey(t)
	otherPublicKey, _ := sshTestKey(t)
	actions := make(chan string, 32)
	spotTestAWS(t, spotTestEast, func(w http.ResponseWriter, r *http.Request) {
		if spotTestSigningRegion(r) != spotTestWest {
			t.Error("expected the explicitly selected inventory region")
		}
		action := r.Form.Get("Action")
		actions <- action
		switch action {
		case "DescribeInstances":
			if r.Form.Get("Filter.1.Value.1") != "spotsh.user" || r.Form.Get("Filter.1.Name") != "tag-key" {
				t.Errorf("unexpected ownership filter %v", r.Form)
			}
			if r.Form.Get("NextToken") == "" {
				const first = `<item><instanceId>i-first</instanceId><imageId>ami-shell</imageId>
					<instanceState><name>running</name></instanceState><instanceType>c6a.large</instanceType>
					<ipAddress>192.0.2.10</ipAddress><dnsName>shell.example</dnsName><subnetId>subnet-first</subnetId>
					<keyName>shell-key</keyName>
					<tagSet><item><key>spotsh.user</key><value>ec2-user</value></item><item><key>spotsh.os</key><value>amzn2023</value></item>
					<item><key>Name</key><value>work shell</value></item></tagSet></item>`
				writeInstanceTestPage(w, first, "page-two")
			} else {
				const second = `<item><instanceId>i-second</instanceId><imageId>ami-second</imageId>
					<instanceState><name>running</name></instanceState><instanceType>c6a.xlarge</instanceType>
					<subnetId>subnet-second</subnetId><keyName>other-key</keyName>
					<tagSet><item><key>spotsh.user</key><value>ubuntu</value></item></tagSet></item>`
				writeInstanceTestPage(w, second+instanceTestPending+instanceTestUnmanaged, "")
			}
		case "DescribeKeyPairs":
			if r.Form.Get("IncludePublicKey") != "true" {
				t.Error("expected public keys for local matching")
			}
			fmt.Fprintf(w, `<DescribeKeyPairsResponse><keySet>
				<item><keyPairId>key-local</keyPairId><keyName>shell-key</keyName><publicKey>%s</publicKey></item>
				<item><keyPairId>key-other</keyPairId><keyName>other-key</keyName><publicKey>%s</publicKey></item>
				</keySet></DescribeKeyPairsResponse>`, publicKey, otherPublicKey)
		case "DescribeSubnets":
			if r.Form.Get("Filter.1.Name") != "subnet-id" ||
				r.Form.Get("Filter.1.Value.1") != "subnet-first" || r.Form.Get("Filter.1.Value.2") != "subnet-second" ||
				r.Form.Get("Filter.1.Value.3") != "" {
				t.Errorf("expected one subnet filter for both IDs, got %v", r.Form)
			}
			fmt.Fprint(w, `<DescribeSubnetsResponse><subnetSet>
				<item><subnetId>subnet-first</subnetId><availabilityZone>us-west-2a</availabilityZone></item>
				<item><subnetId>subnet-second</subnetId><availabilityZone>us-west-2b</availabilityZone></item>
				</subnetSet></DescribeSubnetsResponse>`)
		case "DescribeSpotPriceHistory":
			if r.Form.Get("InstanceType.1") != "c6a.large" || r.Form.Get("InstanceType.2") != "c6a.xlarge" ||
				r.Form.Get("InstanceType.3") != "" {
				t.Errorf("expected one price request for both types, got %v", r.Form)
			}
			fmt.Fprint(w, `<DescribeSpotPriceHistoryResponse><spotPriceHistorySet>
				<item><instanceType>c6a.large</instanceType><availabilityZone>us-west-2a</availabilityZone><spotPrice>0.063</spotPrice></item>
				<item><instanceType>c6a.large</instanceType><availabilityZone>us-west-2b</availabilityZone><spotPrice>0.04</spotPrice></item>
				</spotPriceHistorySet></DescribeSpotPriceHistoryResponse>`)
		case "GetSpotPlacementScores":
			writeInventoryDenied(w)
		default:
			t.Errorf("unexpected inventory call %q", action)
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	keyPath := filepath.Join(os.Getenv("HOME"), ".ssh", "renamed-identity")
	if err := os.MkdirAll(filepath.Dir(keyPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, privateKey, 0600); err != nil {
		t.Fatal(err)
	}

	ctx := t.Context()
	instances, err := New().ListInstances(ctx, spotTestWest)
	if err != nil || len(instances) != 3 {
		t.Fatalf("ListInstances() = %v, %v, want three managed instances", instances, err)
	}
	assertInventoryCalls(t, actions, "DescribeInstances", "DescribeInstances")
	firstText := "  Public IP: 192.0.2.10\n  Login user: ec2-user\n  Local key file: " + keyPath + "\n" +
		"  Instance type: c6a.large\n  Availability zone: us-west-2a\n  Current Spot price: $0.063/hr\n" +
		"  Public DNS name: shell.example\n  Operating system: amzn2023\n"
	secondText := "  Login user: ubuntu\n  Instance type: c6a.xlarge\n  Availability zone: us-west-2b\n"
	var reports sync.WaitGroup
	for i, want := range []string{firstText, secondText} {
		reports.Go(func() {
			if text, err := instances[i].Details(ctx); text != want || err != nil {
				t.Errorf("Details() for %s = %q, %v, want %q", instances[i].ID(), text, err, want)
			}
		})
	}
	reports.Wait()
	assertInventoryCalls(t, actions, "DescribeKeyPairs", "DescribeSubnets", "DescribeSpotPriceHistory", "GetSpotPlacementScores")
}

func TestSpotInstanceDetailsFailureOffline(t *testing.T) {
	const description = `<item><instanceId>i-shell</instanceId><imageId>ami-shell</imageId>
		<instanceState><name>running</name></instanceState><keyName>shell-key</keyName>
		<tagSet><item><key>spotsh.user</key><value>ec2-user</value></item>
		<item><key>Name</key><value>work shell</value></item></tagSet></item>`
	actions := make(chan string, 16)
	spotTestAWS(t, spotTestWest, func(w http.ResponseWriter, r *http.Request) {
		action := r.Form.Get("Action")
		actions <- action
		switch action {
		case "DescribeInstances":
			writeInstanceTestPage(w, description, "")
		case "DescribeKeyPairs":
			writeInventoryDenied(w)
		default:
			t.Errorf("unexpected EC2 action %q", action)
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	inst, err := New().LookupInstance(t.Context(), spotTestWest, "i-shell")
	if err != nil {
		t.Fatal(err)
	}
	assertInventoryCalls(t, actions, "DescribeInstances")
	text, err := inst.Details(t.Context())
	var enrichmentErr *InventoryEnrichmentError
	var apiErr smithy.APIError
	if text != "  Login user: ec2-user\n" || !errors.As(err, &enrichmentErr) ||
		!errors.As(err, &apiErr) || apiErr.ErrorCode() != "UnauthorizedOperation" {
		t.Errorf("Details() = %q, %v, want available login and unauthorized key lookup error", text, err)
	}
	assertInventoryCalls(t, actions, "DescribeKeyPairs")
	name, nameErr := inst.Name()
	state, stateErr := inst.State()
	if inst.ID() != "i-shell" || inst.SourceImageID() != "ami-shell" || name != "work shell" || nameErr != nil ||
		state != spotsh.InstanceStateRunning || stateErr != nil {
		t.Errorf("common fields after Details() error = %s, %s, %q, %v, %s, %v", inst.ID(), inst.SourceImageID(), name, nameErr, state, stateErr)
	}
	assertInventoryCalls(t, actions)
}

func TestSpotInstanceDetailsCancellationOffline(t *testing.T) {
	const descriptions = `<item><instanceId>i-shell</instanceId><keyName>shell-key</keyName>
		<tagSet><item><key>spotsh.user</key><value></value></item></tagSet></item>
		<item><instanceId>i-other</instanceId><keyName>shell-key</keyName>
		<tagSet><item><key>spotsh.user</key><value></value></item></tagSet></item>`
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	actions := make(chan string, 16)
	spotTestAWS(t, spotTestWest, func(w http.ResponseWriter, r *http.Request) {
		action := r.Form.Get("Action")
		actions <- action
		switch action {
		case "DescribeInstances":
			writeInstanceTestPage(w, descriptions, "")
		case "DescribeKeyPairs":
			cancel()
			fmt.Fprint(w, "<DescribeKeyPairsResponse/>")
		default:
			t.Errorf("unexpected EC2 action %q", action)
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	instances, err := New().ListInstances(t.Context(), spotTestWest)
	if err != nil || len(instances) != 2 {
		t.Fatalf("ListInstances() = %v, %v, want two managed instances", instances, err)
	}
	assertInventoryCalls(t, actions, "DescribeInstances")
	if got, err := instances[0].Details(ctx); got != "" || !errors.Is(err, context.Canceled) {
		t.Errorf("canceled Details() = %q, %v, want context.Canceled", got, err)
	}
	assertInventoryCalls(t, actions, "DescribeKeyPairs")
	for _, inst := range instances {
		if got, err := inst.Details(t.Context()); got != "" || !errors.Is(err, context.Canceled) {
			t.Errorf("Details() for %s = %q, %v, want cached cancellation", inst.ID(), got, err)
		}
	}
	assertInventoryCalls(t, actions)
}

type foreignListArgs struct{}

func (foreignListArgs) ProviderID() provider.ProviderID { return ID }

func TestSpotListExtrasOffline(t *testing.T) {
	const keys = "Keys:\n  key-a  first\n  key-z  last\n"
	const vpcs = "VPCs:\n  vpc-a (default)\n    Security group: sg-a  first\n    Security group: sg-z  last\n  vpc-z\n"
	allArgs := &ListArgs{Keys: true, VPCs: true}
	allCalls := []string{"DescribeKeyPairs", "DescribeVpcs", "DescribeSecurityGroups"}
	type testCase struct {
		name  string
		args  provider.ListArgs
		want  string
		calls []string
		err   error
		deny  string
	}
	for _, tc := range []testCase{
		{name: "nil"},
		{name: "typed nil", args: (*ListArgs)(nil)},
		{name: "no sections", args: &ListArgs{}},
		{name: "foreign type", args: foreignListArgs{}, err: errListArgsType},
		{name: "keys only", args: &ListArgs{Keys: true}, want: keys, calls: []string{"DescribeKeyPairs"}},
		{name: "VPCs only", args: &ListArgs{VPCs: true}, want: vpcs, calls: []string{"DescribeVpcs", "DescribeSecurityGroups"}},
		{name: "both", args: allArgs, want: vpcs + keys, calls: allCalls},
		{name: "keys denied", args: allArgs, want: vpcs, deny: "DescribeKeyPairs", calls: allCalls},
		{name: "groups denied", args: allArgs, want: keys, deny: "DescribeSecurityGroups", calls: allCalls},
		{name: "empty", args: allArgs, calls: allCalls},
	} {
		t.Run(tc.name, func(t *testing.T) {
			actions := make(chan string, 16)
			spotTestAWS(t, spotTestWest, func(w http.ResponseWriter, r *http.Request) {
				action := r.Form.Get("Action")
				actions <- action
				if action == tc.deny {
					writeInventoryDenied(w)
					return
				}
				switch action {
				case "DescribeKeyPairs":
					if tc.name == "empty" {
						fmt.Fprint(w, "<DescribeKeyPairsResponse/>")
						return
					}
					fmt.Fprint(w, `<DescribeKeyPairsResponse><keySet>
						<item><keyPairId>key-z</keyPairId><keyName>last</keyName></item>
						<item><keyPairId>key-a</keyPairId><keyName>first</keyName></item>
						</keySet></DescribeKeyPairsResponse>`)
				case "DescribeVpcs":
					if tc.name == "empty" {
						fmt.Fprint(w, "<DescribeVpcsResponse/>")
						return
					}
					fmt.Fprint(w, `<DescribeVpcsResponse><vpcSet>
						<item><vpcId>vpc-z</vpcId></item><item><vpcId>vpc-a</vpcId><isDefault>true</isDefault></item>
						</vpcSet></DescribeVpcsResponse>`)
				case "DescribeSecurityGroups":
					if tc.name == "empty" {
						fmt.Fprint(w, "<DescribeSecurityGroupsResponse/>")
						return
					}
					fmt.Fprint(w, `<DescribeSecurityGroupsResponse><securityGroupInfo>
						<item><vpcId>vpc-a</vpcId><groupId>sg-z</groupId><groupName>last</groupName></item>
						<item><vpcId>vpc-a</vpcId><groupId>sg-a</groupId><groupName>first</groupName></item>
						</securityGroupInfo></DescribeSecurityGroupsResponse>`)
				default:
					t.Errorf("unexpected EC2 action %q", action)
					w.WriteHeader(http.StatusBadRequest)
				}
			})
			var backend provider.Provider = New()
			got, err := backend.ListExtras(t.Context(), spotTestWest, tc.args)
			if got != tc.want {
				t.Errorf("ListExtras() = %q, want %q", got, tc.want)
			}
			if tc.deny != "" {
				var enrichment *InventoryEnrichmentError
				var apiErr smithy.APIError
				if !errors.As(err, &enrichment) || !errors.As(err, &apiErr) || apiErr.ErrorCode() != "UnauthorizedOperation" {
					t.Errorf("ListExtras() error = %v, want enrichment error wrapping EC2 denial", err)
				}
			} else if !errors.Is(err, tc.err) {
				t.Errorf("ListExtras() error = %v, want %v", err, tc.err)
			}
			assertInventoryCalls(t, actions, tc.calls...)
		})
	}
}

func TestSpotInventoryFailuresOffline(t *testing.T) {
	const running = `<item><instanceId>i-shell</instanceId><instanceState><name>running</name></instanceState>
		<instanceType>c6a.large</instanceType><placement><availabilityZone>us-west-2a</availabilityZone></placement>
		<keyName>shell-key</keyName><tagSet><item><key>spotsh.user</key><value>ec2-user</value></item></tagSet></item>`
	for _, failure := range []string{"DescribeKeyPairs", "DescribeSpotPriceHistory", "no price data", "canceled"} {
		t.Run(failure, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			actions := make(chan string, 16)
			spotTestAWS(t, spotTestWest, func(w http.ResponseWriter, r *http.Request) {
				action := r.Form.Get("Action")
				actions <- action
				switch action {
				case "DescribeInstances":
					writeInstanceTestPage(w, running, "")
				case "DescribeKeyPairs":
					if failure == action {
						writeInventoryDenied(w)
					} else {
						fmt.Fprint(w, `<DescribeKeyPairsResponse/>`)
					}
				case "DescribeSpotPriceHistory":
					switch failure {
					case "canceled":
						cancel()
						<-r.Context().Done()
					case action:
						writeInventoryDenied(w)
					default:
						fmt.Fprint(w, `<DescribeSpotPriceHistoryResponse/>`)
					}
				default:
					t.Errorf("unexpected call %q", action)
					w.WriteHeader(http.StatusBadRequest)
				}
			})
			instances, err := New().ListInstances(ctx, spotTestWest)
			if err != nil || len(instances) != 1 || instances[0].ID() != "i-shell" {
				t.Fatalf("ListInstances() = %v, %v, want i-shell", instances, err)
			}
			text, err := instances[0].Details(ctx)
			var enrichment *InventoryEnrichmentError
			var apiErr smithy.APIError
			switch failure {
			case "canceled":
				if text != "" || !errors.Is(err, context.Canceled) {
					t.Fatalf("canceled Details() = %q, %v", text, err)
				}
				return
			case "no price data":
				if err != nil {
					t.Fatalf("empty price history returned error %v", err)
				}
			default:
				if !errors.As(err, &enrichment) || !errors.As(err, &apiErr) || apiErr.ErrorCode() != "UnauthorizedOperation" {
					t.Fatalf("failed detail lookup error = %v, want enrichment error wrapping EC2 denial", err)
				}
			}
			const want = "  Login user: ec2-user\n  Instance type: c6a.large\n  Availability zone: us-west-2a\n"
			if text != want {
				t.Errorf("Details() = %q, want %q", text, want)
			}
			assertInventoryCalls(t, actions, "DescribeInstances", "DescribeKeyPairs", "DescribeSpotPriceHistory")
		})
	}
}

func TestSpotInventorySubnetFallbackOffline(t *testing.T) {
	for _, deny := range []bool{false, true} {
		t.Run(fmt.Sprintf("deny=%t", deny), func(t *testing.T) {
			actions := make(chan string, 16)
			spotTestAWS(t, spotTestWest, func(w http.ResponseWriter, r *http.Request) {
				action := r.Form.Get("Action")
				actions <- action
				switch action {
				case "DescribeInstances":
					writeInstanceTestPage(w, `<item><instanceId>i-shell</instanceId><instanceType>c6a.large</instanceType>
						<subnetId>subnet-gone</subnetId><tagSet><item><key>spotsh.user</key><value>ec2-user</value></item></tagSet></item>`, "")
				case "DescribeSubnets":
					if deny {
						writeInventoryDenied(w)
					} else {
						fmt.Fprint(w, `<DescribeSubnetsResponse/>`)
					}
				default:
					t.Errorf("unexpected inventory call %q", action)
					w.WriteHeader(http.StatusBadRequest)
				}
			})
			instances, err := New().ListInstances(t.Context(), spotTestWest)
			if err != nil || len(instances) != 1 || instances[0].ID() != "i-shell" {
				t.Fatalf("ListInstances() = %v, %v, want i-shell", instances, err)
			}
			text, err := instances[0].Details(t.Context())
			var enrichment *InventoryEnrichmentError
			if (deny && !errors.As(err, &enrichment)) || (!deny && err != nil) {
				t.Errorf("subnet lookup error = %v, deny=%t", err, deny)
			}
			const want = "  Login user: ec2-user\n  Instance type: c6a.large\n"
			if text != want {
				t.Errorf("Details() = %q, want %q", text, want)
			}
			assertInventoryCalls(t, actions, "DescribeInstances", "DescribeSubnets")
		})
	}
}

func writeInventoryDenied(w http.ResponseWriter) {
	w.WriteHeader(http.StatusForbidden)
	fmt.Fprint(w, `<Response><Errors><Error><Code>UnauthorizedOperation</Code><Message>inventory query denied</Message></Error></Errors></Response>`)
}

func assertInventoryCalls(t *testing.T, actions <-chan string, want ...string) {
	t.Helper()
	var got []string
	for len(actions) != 0 {
		got = append(got, <-actions)
	}
	if !slices.Equal(got, want) {
		t.Errorf("inventory AWS operations = %v, want %v", got, want)
	}
}
