/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package spot

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/internal/config"
	"github.com/mikeb26/spotsh/provider"
	providerec2 "github.com/mikeb26/spotsh/provider/aws/ec2"
)

const launchTestImage = `<item><imageId>ami-launch</imageId><name>saved-shell</name><imageState>available</imageState>
	<rootDeviceName>/dev/xvda</rootDeviceName><blockDeviceMapping><item><deviceName>/dev/xvda</deviceName>
	<ebs><volumeSize>8</volumeSize><snapshotId>snap-denied</snapshotId></ebs></item></blockDeviceMapping>
	<tagSet><item><key>custom.user</key><value>other</value></item>
	<item><key>spotsh.user</key><value>shell-user</value></item><item><key>spotsh.os</key><value>debian13</value></item>
	</tagSet></item>`

func launchTestAWS(t *testing.T, handle func(http.ResponseWriter, *http.Request) bool) {
	t.Helper()
	spotTestAWS(t, spotTestEast, func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Authorization"), "Credential=spot-test-key/") ||
			!strings.Contains(r.Header.Get("Authorization"), "/us-west-2/") {
			t.Error("expected test credentials in the selected region us-west-2")
		}
		if handle != nil && handle(w, r) {
			return
		}
		action := r.Form.Get("Action")
		var body string
		switch action {
		case "DescribeImages":
			if r.Form.Get("ImageId.1") != "ami-launch" {
				t.Errorf("image query = %v, want exact AMI ID", r.Form)
			}
			body = "<imagesSet>" + launchTestImage + "</imagesSet>"
		case "DescribeLaunchTemplates", "GetSpotPlacementScores":
		case "CreateLaunchTemplate":
			body = "<launchTemplate><launchTemplateId>lt-local</launchTemplateId></launchTemplate>"
		case "DescribeSpotPriceHistory":
			var prices strings.Builder
			prices.WriteString("<spotPriceHistorySet>")
			for _, instanceType := range launchTestTypes(r) {
				for _, az := range []string{"us-west-2a", "us-west-2b"} {
					fmt.Fprintf(&prices, "<item><instanceType>%s</instanceType><availabilityZone>%s</availabilityZone><spotPrice>0.02</spotPrice></item>", instanceType, az)
				}
			}
			prices.WriteString("</spotPriceHistorySet>")
			body = prices.String()
		case "CreateFleet":
			body = "<fleetId>fleet-local</fleetId><fleetInstanceSet><item><instanceIds><item>i-created</item></instanceIds><instanceType>c6a.large</instanceType></item></fleetInstanceSet>"
		default:
			t.Errorf("unexpected AWS action %q", action)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		fmt.Fprintf(w, "<%sResponse>%s</%sResponse>", action, body, action)
	})
	t.Setenv("AWS_ENDPOINT_URL_SSM", os.Getenv("AWS_ENDPOINT_URL_EC2"))
}

func launchTestTypes(r *http.Request) []types.InstanceType {
	var requested []types.InstanceType
	for n := 1; ; n++ {
		value := r.Form.Get(fmt.Sprintf("InstanceType.%d", n))
		if value == "" {
			return requested
		}
		requested = append(requested, types.InstanceType(value))
	}
}

func checkLaunchForm(t *testing.T, r *http.Request, fields map[string]string) {
	t.Helper()
	for field, want := range fields {
		if got := r.Form.Get(field); got != want {
			t.Errorf("%s %s = %q, want %q", r.Form.Get("Action"), field, got, want)
		}
	}
}

func TestSpotLaunchOverridesOffline(t *testing.T) {
	for _, useSaved := range []bool{true, false} {
		t.Run(fmt.Sprintf("saved-types=%t", useSaved), func(t *testing.T) {
			p := New()
			var backend provider.Provider = p
			defaultTypes, defaultPrice := DefaultInstanceTypes, DefaultMaxSpotPrice
			key, group, rootSize := "default-key", "sg-default", int32(64)
			if useSaved {
				defaultTypes, defaultPrice = []types.InstanceType{"m6a.large", "c6i.large"}, "0.15"
				key, group, rootSize = "saved-key", "sg-saved", 48
			}
			type launchCase struct {
				args                      provider.LaunchArgs
				types                     []types.InstanceType
				price, key, group, az, os string
				rootSize                  int32
			}
			var typedNil *LaunchArgs
			cases := []launchCase{
				{&LaunchArgs{
					InstanceTypes: []types.InstanceType{"c6a.large"}, MaxSpotPrice: "0.07", AzNames: []string{"us-west-2b"},
					KeyPair: "override-key", SecurityGroupId: "sg-override", RootVolSizeInGiB: 29, AttachRoleName: "launch-role", InitCmd: "echo hello",
				}, []types.InstanceType{"c6a.large"}, "0.07", "override-key", "sg-override", "us-west-2b", "debian13", 29},
				{&LaunchArgs{MaxSpotPrice: "0.04"}, defaultTypes, "0.04", key, group, "us-west-2a", "debian13", rootSize},
				{nil, defaultTypes, defaultPrice, key, group, "us-west-2a", "debian13", rootSize},
				{typedNil, defaultTypes, defaultPrice, key, group, "us-west-2a", "debian13", rootSize},
			}
			current := atomic.Int32{}
			var fleets atomic.Int32
			launchTestAWS(t, func(w http.ResponseWriter, r *http.Request) bool {
				index := int(current.Load())
				tc := cases[index]
				switch r.Form.Get("Action") {
				case "DescribeSnapshots":
					t.Error("launch queried snapshot size")
					w.WriteHeader(http.StatusForbidden)
					return true
				case "DescribeSpotPriceHistory":
					if got := launchTestTypes(r); !slices.Equal(got, tc.types) {
						t.Errorf("call %d requested types %v, want %v", index, got, tc.types)
					}
				case "CreateLaunchTemplate":
					fields := map[string]string{
						"LaunchTemplateData.ImageId":                                                        "ami-launch",
						"LaunchTemplateData.KeyName":                                                        tc.key,
						"LaunchTemplateData.SecurityGroupId.1":                                              tc.group,
						"LaunchTemplateData.BlockDeviceMapping.1.DeviceName":                                "/dev/xvda",
						"LaunchTemplateData.BlockDeviceMapping.1.Ebs.VolumeSize":                            strconv.Itoa(int(tc.rootSize)),
						"LaunchTemplateData.InstanceMarketOptions.SpotOptions.MaxPrice":                     tc.price,
						"LaunchTemplateData.InstanceMarketOptions.SpotOptions.SpotInstanceType":             "one-time",
						"LaunchTemplateData.InstanceMarketOptions.SpotOptions.InstanceInterruptionBehavior": "terminate",
						"LaunchTemplateData.TagSpecification.1.Tag.1.Key":                                   "spotsh.user",
						"LaunchTemplateData.TagSpecification.1.Tag.1.Value":                                 "shell-user",
						"LaunchTemplateData.TagSpecification.1.Tag.2.Key":                                   "spotsh.os",
						"LaunchTemplateData.TagSpecification.1.Tag.2.Value":                                 tc.os,
						"LaunchTemplateData.TagSpecification.1.Tag.3.Key":                                   "spotsh.vpn",
						"LaunchTemplateData.TagSpecification.1.Tag.3.Value":                                 "false",
					}
					if index == 0 {
						fields["LaunchTemplateData.IamInstanceProfile.Name"] = "launch-role"
						fields["LaunchTemplateData.UserData"] = base64.StdEncoding.EncodeToString([]byte("echo hello"))
					}
					checkLaunchForm(t, r, fields)
				case "CreateFleet":
					fleets.Add(1)
					checkLaunchForm(t, r, map[string]string{
						"Type": "instant", "TargetCapacitySpecification.TotalTargetCapacity": "1",
						"TargetCapacitySpecification.DefaultTargetCapacityType": "spot",
						"SpotOptions.AllocationStrategy":                        "capacity-optimized", "SpotOptions.MaxTotalPrice": tc.price,
						"LaunchTemplateConfigs.1.LaunchTemplateSpecification.LaunchTemplateId": "lt-local",
						"LaunchTemplateConfigs.1.Overrides.1.InstanceType":                     string(tc.types[0]),
						"LaunchTemplateConfigs.1.Overrides.1.AvailabilityZone":                 tc.az,
					})
					if index == 0 && r.Form.Get("LaunchTemplateConfigs.1.Overrides.2.InstanceType") != "" {
						t.Errorf("single type and AZ produced extra overrides: %v", r.Form)
					}
				}
				return false
			})
			file, err := p.settingsFile()
			if err != nil {
				t.Fatal(err)
			}
			saved := settings{
				KeyPairs:       map[provider.RegionID]string{spotTestWest: key},
				SecurityGroups: map[provider.RegionID]string{spotTestWest: group},
			}
			if useSaved {
				saved.InstanceTypes, saved.MaxSpotPrice, saved.RootVolSizeInGiB = defaultTypes, defaultPrice, rootSize
			}
			if err := file.Save(saved); err != nil {
				t.Fatal(err)
			}
			globalFile, err := config.GlobalFile()
			if err != nil {
				t.Fatal(err)
			}
			if err := globalFile.Save(config.Settings{DefaultOS: "unrecognized"}); err != nil {
				t.Fatal(err)
			}
			global, err := globalFile.Load()
			if err != nil {
				t.Fatal(err)
			}
			for i, tc := range cases {
				current.Store(int32(i))
				inst, err := backend.Launch(t.Context(), spotTestWest,
					spotsh.InstanceLaunchOptions{ImageID: "ami-launch", OS: global.OperatingSystem()}, tc.args)
				if err != nil || inst == nil || inst.ID() != "i-created" || inst.SourceImageID() != "ami-launch" {
					t.Fatalf("launch %d = %v, %v", i, inst, err)
				}
				if state, err := inst.State(); state != spotsh.InstanceStatePending || err != nil {
					t.Fatalf("launch state = %q, %v", state, err)
				}
			}
			if got := fleets.Load(); got != int32(len(cases)) {
				t.Fatalf("Fleet calls = %d, want %d", got, len(cases))
			}
		})
	}
}

func TestSpotLaunchImageSelectionOffline(t *testing.T) {
	for _, name := range []string{"AMI name", "default OS", "selected OS"} {
		t.Run(name, func(t *testing.T) {
			var keyCreates atomic.Int32
			_, privateKey := sshTestKey(t)
			expectedKey := providerec2.GetDefaultKeyName(aws.Config{Region: string(spotTestWest)})
			opts := spotsh.InstanceLaunchOptions{}
			args := &LaunchArgs{}
			if name == "AMI name" {
				args.AmiName, args.User = "saved-shell", "explicit-user"
			} else if name == "selected OS" {
				opts.OS = spotsh.AmazonLinux2023Min
			}
			launchTestAWS(t, func(w http.ResponseWriter, r *http.Request) bool {
				if target := r.Header.Get("X-Amz-Target"); target != "" {
					if target != "AmazonSSM.GetParameter" || name == "AMI name" {
						t.Errorf("unexpected SSM target %q for %s", target, name)
					}
					var parameter struct{ Name string }
					if err := json.NewDecoder(r.Body).Decode(&parameter); err != nil {
						t.Error(err)
					}
					flavor := "kernel-default"
					if name == "selected OS" {
						flavor = "minimal-kernel-default"
					}
					if want := "/aws/service/ami-amazon-linux-latest/al2023-ami-" + flavor + "-x86_64"; parameter.Name != want {
						t.Errorf("SSM parameter = %q, want %q", parameter.Name, want)
					}
					w.Header().Set("Content-Type", "application/x-amz-json-1.1")
					fmt.Fprint(w, `{"Parameter":{"Value":"ami-launch"}}`)
					return true
				}
				switch action := r.Form.Get("Action"); action {
				case "DescribeImages":
					if r.Form.Get("Owner.1") == "self" && name == "AMI name" {
						fmt.Fprint(w, "<DescribeImagesResponse><imagesSet>"+launchTestImage+"</imagesSet></DescribeImagesResponse>")
						return true
					}
				case "CreateKeyPair":
					keyCreates.Add(1)
					checkLaunchForm(t, r, map[string]string{"KeyName": expectedKey})
					fmt.Fprintf(w, "<CreateKeyPairResponse><keyMaterial>%s</keyMaterial></CreateKeyPairResponse>", privateKey)
					return true
				case "DescribeVpcs":
					fmt.Fprint(w, "<DescribeVpcsResponse><vpcSet><item><vpcId>vpc-default</vpcId><isDefault>true</isDefault></item></vpcSet></DescribeVpcsResponse>")
					return true
				case "DescribeSecurityGroups":
					fmt.Fprint(w, "<DescribeSecurityGroupsResponse><securityGroupInfo><item><groupId>sg-default</groupId><groupName>default</groupName><vpcId>vpc-default</vpcId></item></securityGroupInfo></DescribeSecurityGroupsResponse>")
					return true
				case "CreateLaunchTemplate":
					user, osName := "ec2-user", "amzn2023"
					if name == "AMI name" {
						user, osName = "explicit-user", "debian13"
					} else if name == "selected OS" {
						osName = "amzn2023min"
					}
					checkLaunchForm(t, r, map[string]string{
						"LaunchTemplateData.KeyName": expectedKey, "LaunchTemplateData.SecurityGroupId.1": "sg-default",
						"LaunchTemplateData.TagSpecification.1.Tag.1.Value": user,
						"LaunchTemplateData.TagSpecification.1.Tag.2.Value": osName,
					})
				}
				return false
			})
			p := New()
			for range 2 {
				inst, err := p.Launch(t.Context(), spotTestWest, opts, args)
				if err != nil || inst == nil || inst.ID() != "i-created" || inst.SourceImageID() != "ami-launch" {
					t.Fatalf("launch = %v, %v", inst, err)
				}
			}
			if got := keyCreates.Load(); got != 1 {
				t.Errorf("default key created %d times, want once", got)
			}
		})
	}
}

type foreignLaunchArgs struct{}

func (foreignLaunchArgs) ProviderID() provider.ProviderID { return ID }

func TestSpotLaunchAggregateRegionOffline(t *testing.T) {
	spotTestAWS(t, spotTestEast, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("aggregate launch made EC2 request %q", r.Form.Get("Action"))
		w.WriteHeader(http.StatusBadRequest)
	})
	if result, err := New().Launch(t.Context(), "all", spotsh.InstanceLaunchOptions{}, nil); result != nil || !errors.Is(err, errAllEC2Regions) {
		t.Errorf("aggregate launch = %+v, %v, want single-region error", result, err)
	}
}

func TestSpotLaunchErrorsOffline(t *testing.T) {
	for _, tc := range []struct {
		name, message string
		args          provider.LaunchArgs
	}{
		{"wrong args", "requires *spot.LaunchArgs", foreignLaunchArgs{}},
		{"conflicting AMIs", "mutually exclusive", &LaunchArgs{AmiName: "saved-shell"}},
		{"unavailable AMI", "expected available", nil},
		{"unspecified AMI state", "expected available", nil},
		{"missing AMI", "Unexpected image count", nil},
		{"blank login", "no login user tag", nil},
		{"empty Fleet", "InsufficientInstanceCapacity", nil},
		{"blank Fleet instance ID", "empty instance ID", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var removedFleet atomic.Bool
			fleetFailure := tc.name == "empty Fleet" || tc.name == "blank Fleet instance ID"
			launchTestAWS(t, func(w http.ResponseWriter, r *http.Request) bool {
				switch r.Form.Get("Action") {
				case "DescribeImages":
					var image string
					switch tc.name {
					case "unavailable AMI":
						image = strings.Replace(launchTestImage, "<imageState>available", "<imageState>pending", 1)
					case "unspecified AMI state":
						image = strings.Replace(launchTestImage, "<imageState>available</imageState>", "", 1)
					case "missing AMI":
					case "blank login":
						image = launchTestImage[:strings.Index(launchTestImage, "<tagSet>")] + "</item>"
					case "empty Fleet", "blank Fleet instance ID":
						return false
					default:
						t.Error("invalid args reached EC2")
					}
					fmt.Fprint(w, "<DescribeImagesResponse><imagesSet>"+image+"</imagesSet></DescribeImagesResponse>")
					return true
				case "CreateFleet":
					if tc.name == "blank Fleet instance ID" {
						fmt.Fprint(w, "<CreateFleetResponse><fleetId>fleet-local</fleetId><fleetInstanceSet><item><instanceIds><item></item></instanceIds></item></fleetInstanceSet></CreateFleetResponse>")
					} else {
						fmt.Fprint(w, "<CreateFleetResponse><fleetId>fleet-local</fleetId><errorSet><item><errorCode>InsufficientInstanceCapacity</errorCode></item></errorSet></CreateFleetResponse>")
					}
					return true
				case "DeleteFleets":
					checkLaunchForm(t, r, map[string]string{"FleetId.1": "fleet-local", "TerminateInstances": "true"})
					removedFleet.Store(true)
					fmt.Fprint(w, "<DeleteFleetsResponse/>")
					return true
				}
				if !fleetFailure {
					t.Errorf("invalid launch reached AWS action %q", r.Form.Get("Action"))
				}
				return false
			})
			p := New()
			if tc.name == "wrong args" || tc.name == "conflicting AMIs" {
				t.Setenv("AWS_PROFILE", "invalid-profile")
			}
			file, err := p.settingsFile()
			if err != nil {
				t.Fatal(err)
			}
			if err := file.Save(settings{
				KeyPairs:       map[provider.RegionID]string{spotTestWest: "configured-key"},
				SecurityGroups: map[provider.RegionID]string{spotTestWest: "sg-configured"},
			}); err != nil {
				t.Fatal(err)
			}
			inst, err := p.Launch(t.Context(), spotTestWest, spotsh.InstanceLaunchOptions{ImageID: "ami-launch"}, tc.args)
			if inst != nil || err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("launch = %v, %v, want %q", inst, err, tc.message)
			}
			if fleetFailure && !removedFleet.Load() {
				t.Error("failed Fleet was not cleaned up")
			}
		})
	}
}

func TestSpotLaunchPreparationCancellationOffline(t *testing.T) {
	for _, action := range []string{"DescribeImages", "CreateKeyPair", "DescribeVpcs"} {
		t.Run(action, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			launchTestAWS(t, func(w http.ResponseWriter, r *http.Request) bool {
				if r.Form.Get("Action") == action {
					cancel()
					<-r.Context().Done()
					return true
				}
				if r.Form.Get("Action") == "DescribeImages" {
					return false
				}
				t.Errorf("unexpected preparation action %q before cancellation", r.Form.Get("Action"))
				w.WriteHeader(http.StatusForbidden)
				return true
			})
			args := &LaunchArgs{KeyPair: "configured-key"}
			opts := spotsh.InstanceLaunchOptions{ImageID: "ami-launch"}
			switch action {
			case "DescribeImages":
				args.AmiName, opts.ImageID = "saved-shell", ""
			case "CreateKeyPair":
				args.KeyPair = ""
			}
			if inst, err := New().Launch(ctx, spotTestWest, opts, args); inst != nil || !errors.Is(err, context.Canceled) {
				t.Fatalf("launch = %v, %v, want context.Canceled", inst, err)
			}
		})
	}
}
