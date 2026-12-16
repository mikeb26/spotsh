/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"reflect"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/mikeb26/spotsh"
	spotbackend "github.com/mikeb26/spotsh/cmd/spotsh/backend/aws/ec2/spot"
	"github.com/mikeb26/spotsh/internal/config"
	"github.com/mikeb26/spotsh/provider"
	"github.com/mikeb26/spotsh/provider/aws/ec2/spot"
)

type launchRecorder struct {
	provider.Provider
	id       provider.ProviderID
	hints    []provider.RegionID
	launches []launchCall
}

type launchCall struct {
	region provider.RegionID
	opts   spotsh.InstanceLaunchOptions
	args   provider.LaunchArgs
}

type launchedInstance struct{ spotsh.Instance }

func (launchedInstance) ID() spotsh.InstanceID { return "native/path" }

func (p *launchRecorder) ID() provider.ProviderID { return p.id }

func (p *launchRecorder) ResolveRegion(_ context.Context, hint provider.RegionID) (provider.RegionID, error) {
	p.hints = append(p.hints, hint)
	return "resolved-region", nil
}

func (p *launchRecorder) Launch(_ context.Context, region provider.RegionID, opts spotsh.InstanceLaunchOptions, args provider.LaunchArgs) (spotsh.Instance, error) {
	p.launches = append(p.launches, launchCall{region, opts, args})
	return launchedInstance{}, nil
}

func TestSpotLaunchFlagsOffline(t *testing.T) {
	c, _, out, _ := newDispatchFixture(t)
	recorder := &launchRecorder{id: spot.ID}
	c.backends[0].Provider = recorder
	settings, err := config.GlobalFile()
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Save(config.Settings{DefaultOS: "debian13"}); err != nil {
		t.Fatal(err)
	}
	upgrades := 0
	c.checkUpgrade = func() bool {
		upgrades++
		return false
	}

	for _, test := range []struct {
		flags string
		opts  spotsh.InstanceLaunchOptions
		args  spot.LaunchArgs
	}{
		{"--spotprice 0.14", spotsh.InstanceLaunchOptions{OS: spotsh.Debian13}, spot.LaunchArgs{MaxSpotPrice: "0.14"}},
		{"--types c6a.large --os ubuntu24.04", spotsh.InstanceLaunchOptions{OS: spotsh.Ubuntu24_04}, spot.LaunchArgs{InstanceTypes: []types.InstanceType{"c6a.large"}}},
		{"--os ubuntu24.04 --types c6a.large", spotsh.InstanceLaunchOptions{OS: spotsh.Ubuntu24_04}, spot.LaunchArgs{InstanceTypes: []types.InstanceType{"c6a.large"}}},
		{"--image ami-123", spotsh.InstanceLaunchOptions{ImageID: "ami-123"}, spot.LaunchArgs{}},
		{"--ami ami-123", spotsh.InstanceLaunchOptions{ImageID: "ami-123"}, spot.LaunchArgs{}},
		{"--image ami-123 --ami ami-123", spotsh.InstanceLaunchOptions{ImageID: "ami-123"}, spot.LaunchArgs{}},
		{"--ami-name snapshot --user ubuntu --azs a,b --key test-key --sgid sg-123 --role test-role --initcmd date", spotsh.InstanceLaunchOptions{}, spot.LaunchArgs{
			AmiName: "snapshot", User: "ubuntu", AzNames: []string{"a", "b"}, KeyPair: "test-key", SecurityGroupId: "sg-123",
			AttachRoleName: "test-role", InitCmd: "date",
		}},
		{"", spotsh.InstanceLaunchOptions{OS: spotsh.Debian13}, spot.LaunchArgs{}},
	} {
		t.Run(test.flags, func(t *testing.T) {
			out.Reset()
			prev := len(recorder.launches)
			args := append([]string{"--region", "region-hint", "launch"}, strings.Fields(test.flags)...)
			if err := c.run(args); err != nil {
				t.Fatal(err)
			}
			want := launchCall{"resolved-region", test.opts, &test.args}
			if len(recorder.launches) != prev+1 || !reflect.DeepEqual(recorder.launches[prev], want) {
				t.Fatalf("new launches = %+v, want %+v", recorder.launches[prev:], want)
			}
			if recorder.hints[prev] != "region-hint" || upgrades != prev+1 || out.String() != "Launched native/path\n" {
				t.Fatalf("region hints = %v, upgrade checks = %d, output = %q", recorder.hints, upgrades, out)
			}
		})
	}
}

func TestLaunchSelectedBinderOffline(t *testing.T) {
	c, _, _, _ := newDispatchFixture(t)
	recorder := &launchRecorder{id: fixtureBackendID}
	c.backends[1].Provider = recorder
	c.checkUpgrade = nil
	binds, parses := 0, 0
	c.backends[0].BindLaunchFlags = func(*flag.FlagSet, *spotsh.InstanceLaunchOptions, provider.RegionID) (provider.LaunchArgs, func() error) {
		t.Fatal("bound unselected Spot flags")
		return nil, nil
	}
	c.backends[1].BindLaunchFlags = func(f *flag.FlagSet, _ *spotsh.InstanceLaunchOptions, _ provider.RegionID) (provider.LaunchArgs, func() error) {
		binds++
		args := &fixtureLaunchArgs{}
		f.Func("fixture-flavor", "Fixture shell flavor", func(value string) error {
			parses++
			args.flavor = value
			return nil
		})
		return args, nil
	}
	if err := c.run([]string{"--backend", string(fixtureBackendID), "launch", "--fixture-flavor", "tiny", "--image", "fixture/image"}); err != nil {
		t.Fatal(err)
	}
	if binds != 1 || parses != 1 {
		t.Fatalf("binder calls = %d, option parses = %d", binds, parses)
	}
	want := launchCall{"resolved-region", spotsh.InstanceLaunchOptions{ImageID: "fixture/image", OS: spotsh.DefaultOperatingSystem}, &fixtureLaunchArgs{"tiny"}}
	if len(recorder.launches) != 1 || !reflect.DeepEqual(recorder.launches[0], want) {
		t.Fatalf("launches = %+v, want %+v", recorder.launches, want)
	}
}

type fixtureLaunchArgs struct{ flavor string }

func (*fixtureLaunchArgs) ProviderID() provider.ProviderID { return fixtureBackendID }

func TestLaunchFlagConflictsOffline(t *testing.T) {
	c, _, _, _ := newDispatchFixture(t)
	recorder := &launchRecorder{id: spot.ID}
	c.backends[0].Provider = recorder
	for _, test := range []struct {
		flags string
		want  error
	}{
		{"launch --image ami-123 --ami ami-456", spotbackend.ErrConflictingImageAliases},
		{"launch --ami ami-456 --image ami-123", spotbackend.ErrConflictingImageAliases},
		{"launch --ami ami-123 --ami-name snapshot", spotbackend.ErrConflictingAMIFlags},
		{"launch --image ami-123 --ami-name snapshot", spotbackend.ErrConflictingAMIFlags},
		{"launch --os debian13 --image ami-123", spotbackend.ErrConflictingOSAndAMIFlags},
		{"launch --ami ami-123 --os ubuntu24.04", spotbackend.ErrConflictingOSAndAMIFlags},
		{"launch --ami-name snapshot --os=", spotbackend.ErrConflictingOSAndAMIFlags},
		{"launch --user root", spotbackend.ErrUnexpectedUserFlag},
		{"--region all launch", errAggregateRegion},
	} {
		t.Run(test.flags, func(t *testing.T) {
			if err := c.run(strings.Fields(test.flags)); !errors.Is(err, test.want) {
				t.Fatalf("launch error = %v, want %v", err, test.want)
			}
		})
	}
	if err := c.run([]string{"launch", "--os", "unknown"}); err == nil || !strings.Contains(err.Error(), "unrecognized OS") {
		t.Errorf("launch with invalid OS = %v", err)
	}
	if len(recorder.hints) != 0 || len(recorder.launches) != 0 {
		t.Fatalf("invalid launch called the provider: hints %v, launches %+v", recorder.hints, recorder.launches)
	}
}

func TestLaunchHelpDefaultsOffline(t *testing.T) {
	c, _, _, errOut := newDispatchFixture(t)
	recorder := &launchRecorder{id: spot.ID}
	c.backends[0].Provider = recorder
	settings, err := config.GlobalFile()
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Save(config.Settings{DefaultOS: "ubuntu24.04"}); err != nil {
		t.Fatal(err)
	}

	path, err := config.ProviderPath(spot.ID)
	if err != nil {
		t.Fatal(err)
	}
	builtInTypes := make([]string, 0, len(spot.DefaultInstanceTypes))
	for _, instanceType := range spot.DefaultInstanceTypes {
		builtInTypes = append(builtInTypes, string(instanceType))
	}
	for _, test := range []struct {
		name, region, saved string
		sdkRegion           bool
		want                []string
	}{
		{
			name:  "built-ins with invalid AWS profile",
			saved: `{}`,
			want:  []string{"(default " + strings.Join(builtInTypes, ",") + ")", "(default \"" + spot.DefaultMaxSpotPrice + "\")"},
		},
		{
			name:  "saved Spot region with invalid AWS profile",
			saved: `{"DefaultRegion":"us-east-2","InstanceTypes":["c6a.large","c5.large"],"MaxSpotPrice":"0.15","KeyPairs":{"us-east-2":"saved-key"},"SecurityGroups":{"us-east-2":"saved-group"}}`,
			want:  []string{`(default c6a.large,c5.large)`, `(default "0.15")`, `(default "saved-key")`, `(default "saved-group")`},
		},
		{
			name:   "explicit region",
			region: "us-west-2",
			saved:  `{"DefaultRegion":"us-east-2","KeyPairs":{"us-east-2":"saved-key","us-west-2":"west-key"},"SecurityGroups":{"us-west-2":"west-group"}}`,
			want:   []string{`(default "west-key")`, `(default "west-group")`},
		},
		{
			name:      "SDK region",
			sdkRegion: true,
			saved:     `{"KeyPairs":{"us-east-1":"sdk-key"},"SecurityGroups":{"us-east-1":"sdk-group"}}`,
			want:      []string{`(default "sdk-key")`, `(default "sdk-group")`},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.sdkRegion {
				t.Setenv("AWS_PROFILE", "")
				t.Setenv("AWS_REGION", "us-east-1")
			}
			file := config.File[json.RawMessage]{Path: path}
			if err := file.Save(json.RawMessage(test.saved)); err != nil {
				t.Fatal(err)
			}
			var args []string
			if test.region != "" {
				args = append(args, "--region", test.region)
			}
			errOut.Reset()
			if err := c.run(append(args, "launch", "-h")); !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("launch help = %v", err)
			}
			output := errOut.String()
			for _, want := range append(test.want, "-image ", "-ami ", "-os ", `(default "ubuntu24.04")`) {
				if !strings.Contains(output, want) {
					t.Errorf("help missing %q in %s", want, output)
				}
			}
			if strings.Contains(output, "-fixture-flavor ") {
				t.Fatalf("help includes unselected backend flags: %s", output)
			}
		})
	}
	if len(recorder.hints) != 0 || len(recorder.launches) != 0 {
		t.Fatalf("launch help called the provider: hints %v, launches %+v", recorder.hints, recorder.launches)
	}
}
