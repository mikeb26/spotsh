/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/cmd/spotsh/backend"
	spotbackend "github.com/mikeb26/spotsh/cmd/spotsh/backend/aws/ec2/spot"
	"github.com/mikeb26/spotsh/cmd/spotsh/backend/aws/lambda/microvm"
	"github.com/mikeb26/spotsh/internal/config"
	"github.com/mikeb26/spotsh/provider"
	"github.com/mikeb26/spotsh/provider/aws/ec2/spot"
)

const fixtureBackendID provider.ProviderID = "test/other"

type dispatchProvider struct {
	provider.Provider
	regions []provider.RegionID
}

func (*dispatchProvider) ID() provider.ProviderID { return fixtureBackendID }

var errDispatchReached = errors.New("fixture region resolution reached")

func (p *dispatchProvider) ResolveRegion(_ context.Context, region provider.RegionID) (provider.RegionID, error) {
	p.regions = append(p.regions, region)
	return "", errDispatchReached
}

func newDispatchFixture(t *testing.T) (cli, *dispatchProvider, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "aws-config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "aws-credentials"))
	t.Setenv("AWS_PROFILE", "missing-spotsh-test-profile")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")

	fake := &dispatchProvider{}
	fixture := backend.Backend{
		Provider: fake,
		BindLaunchFlags: func(f *flag.FlagSet, _ *spotsh.InstanceLaunchOptions, _ provider.RegionID) (provider.LaunchArgs, func() error) {
			f.String("fixture-flavor", "", "Fixture shell flavor")
			return nil, nil
		},
	}
	var out, errOut bytes.Buffer
	c := cli{
		ctx: context.Background(), backends: []backend.Backend{spotbackend.New(), fixture}, out: &out, errOut: &errOut,
		checkUpgrade: func() {
			t.Error("unexpected release check")
		},
	}
	return c, fake, &out, &errOut
}

func TestBackendSelectionOffline(t *testing.T) {
	c, _, out, _ := newDispatchFixture(t)
	settings, err := config.GlobalFile()
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name, args string
		save, want provider.ProviderID
	}{
		{name: "built in", want: spot.ID},
		{name: "saved", save: fixtureBackendID, want: fixtureBackendID},
		{name: "explicit", args: string(spot.ID), save: fixtureBackendID, want: spot.ID},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out.Reset()
			if err := settings.Save(config.Settings{DefaultProvider: tt.save}); err != nil {
				t.Fatal(err)
			}
			args := []string{"--help"}
			if tt.args != "" {
				args = append([]string{"--backend", tt.args}, args...)
			}
			if err := c.run(args); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), "Launch flags for "+string(tt.want)+":") {
				t.Fatalf("help did not select %s:\n%s", tt.want, out)
			}
		})
	}

	if err := settings.Save(config.Settings{DefaultProvider: "missing"}); err != nil {
		t.Fatal(err)
	}
	if err := c.run([]string{"help"}); err == nil || !strings.Contains(err.Error(), `unknown backend "missing"`) {
		t.Fatalf("unknown saved backend returned %v", err)
	}

	for _, id := range []string{"missing", ""} {
		err := c.run([]string{"--backend", id, "help"})
		if err == nil || !strings.Contains(err.Error(), "unknown backend") ||
			!strings.Contains(err.Error(), string(spot.ID)) ||
			!strings.Contains(err.Error(), string(fixtureBackendID)) {
			t.Fatalf("unknown backend %q returned %v", id, err)
		}
	}
}

func TestSharedCommandHelpOffline(t *testing.T) {
	c, fake, out, errOut := newDispatchFixture(t)
	c.backends = append(registeredBackends(errOut), c.backends[1])
	// Reading a provider's settings during help would fail.
	for _, id := range []provider.ProviderID{spot.ID, microvm.ID, fixtureBackendID} {
		path, err := config.ProviderPath(id)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
			t.Fatal(err)
		}
	}

	var commandLists []string
	type backendHelp struct {
		id   provider.ProviderID
		flag string
	}
	for _, tt := range []backendHelp{
		{spot.ID, "-ami"},
		{microvm.ID, "-image-archive"},
		{fixtureBackendID, "-fixture-flavor"},
	} {
		prefix := []string{"--backend", string(tt.id)}
		out.Reset()
		if err := c.run(append(slices.Clone(prefix), "help")); err != nil {
			t.Fatal(err)
		}
		_, list, ok := strings.Cut(out.String(), "Available commands:\n")
		if !ok {
			t.Fatalf("no command list in help:\n%s", out)
		}
		list, _, _ = strings.Cut(list, "\n\n")
		commandLists = append(commandLists, list)
		checkLaunchHelp(t, out.String(), tt.flag)

		checkInventoryHelp(t, out.String(), tt.id == spot.ID)
		checkPriceHelp(t, out.String(), tt.id == spot.ID)
		for _, text := range []string{"image --name NAME", "Amazon Linux 2023", "routing offline", "terminate --instance-id ID"} {
			if !strings.Contains(out.String(), text) {
				t.Errorf("help for %s is missing %q", tt.id, text)
			}
		}

		for _, name := range []string{"config", "info", "ls", "launch", "price", "ssh", "scp", "terminate", "upgrade", "version", "vpn", "image"} {
			errOut.Reset()
			if err := c.run(append(slices.Clone(prefix), name, "--help")); !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("%s %s --help returned %v", tt.id, name, err)
			}
			if name == "info" || name == "ls" {
				checkInventoryHelp(t, errOut.String(), tt.id == spot.ID)
			}
			if name == "price" {
				checkPriceHelp(t, errOut.String(), tt.id == spot.ID)
			}
			if name == "launch" {
				checkLaunchHelp(t, errOut.String(), tt.flag)
			}
		}
	}
	if commandLists[0] != commandLists[1] || commandLists[0] != commandLists[2] ||
		!strings.Contains(commandLists[0], "info, ls") || len(fake.regions) != 0 {
		t.Fatalf("command lists = %q, region calls = %v", commandLists, fake.regions)
	}
}

func checkLaunchHelp(t *testing.T, help, backendFlag string) {
	t.Helper()
	for _, name := range []string{"-image", "-os", "-ami", "-image-archive", "-fixture-flavor"} {
		want := name == "-image" || name == "-os" || name == backendFlag
		if strings.Contains(help, "\n  "+name+" ") != want {
			t.Errorf("unexpected visibility for %s:\n%s", name, help)
		}
	}
}

func checkInventoryHelp(t *testing.T, help string, spotFlags bool) {
	t.Helper()
	for _, name := range []string{"-instances", "-images", "-all"} {
		if !strings.Contains(help, name) {
			t.Errorf("inventory help is missing %s:\n%s", name, help)
		}
	}
	for _, name := range []string{"-keys", "-vpcs"} {
		if strings.Contains(help, name) != spotFlags {
			t.Errorf("unexpected visibility for %s:\n%s", name, help)
		}
	}
}

func checkPriceHelp(t *testing.T, help string, spotFlags bool) {
	t.Helper()
	if !strings.Contains(help, "-output csv") {
		t.Errorf("price help is missing the CSV option:\n%s", help)
	}
	for _, name := range []string{"-types ", "-all-azs", "-sort-vcpu"} {
		if strings.Contains(help, name) != spotFlags {
			t.Errorf("unexpected visibility for %s:\n%s", name, help)
		}
	}
}

func TestDispatchAfterParsingOffline(t *testing.T) {
	c, fake, _, _ := newDispatchFixture(t)
	fakeArgs := []string{"--backend", string(fixtureBackendID), "--region", "fixture-region"}
	for _, args := range [][]string{
		{"--no-such-global"},
		{"--backend", string(spot.ID), "launch", "--fixture-flavor", "tiny"},
		append(slices.Clone(fakeArgs), "launch", "--ami", "ami-123"),
		append(slices.Clone(fakeArgs), "ls", "--no-such-flag"),
		append(slices.Clone(fakeArgs), "vpn", "start", "--no-such-flag"),
	} {
		if err := c.run(args); err == nil || !strings.Contains(err.Error(), "flag provided but not defined") {
			t.Fatalf("%v returned %v", args, err)
		}
	}
	if len(fake.regions) != 0 {
		t.Fatalf("invalid flags resolved region: %v", fake.regions)
	}
	for _, args := range [][]string{{"info"}, {"ls"}, {"launch", "--fixture-flavor", "tiny"}} {
		if err := c.run(append(slices.Clone(fakeArgs), args...)); !errors.Is(err, errDispatchReached) {
			t.Fatalf("%v returned %v", args, err)
		}
	}
	if want := []provider.RegionID{"fixture-region", "fixture-region", "fixture-region"}; !slices.Equal(fake.regions, want) {
		t.Fatalf("resolved regions = %v, want %v", fake.regions, want)
	}
}

func TestIndependentCommandsOffline(t *testing.T) {
	c, _, out, _ := newDispatchFixture(t)
	settings, err := config.GlobalFile()
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Save(config.Settings{DefaultProvider: "unavailable"}); err != nil {
		t.Fatal(err)
	}
	if err := c.run([]string{"version"}); err != nil || !strings.Contains(out.String(), versionText) {
		t.Fatalf("version returned %v and %q", err, out)
	}
	if err := c.run([]string{"config", "--help"}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("config --help returned %v", err)
	}
	savedVersion := versionText
	versionText = DevVersionText
	defer func() { versionText = savedVersion }()
	if err := c.run([]string{"upgrade"}); err != nil {
		t.Fatalf("upgrade returned %v", err)
	}
}
