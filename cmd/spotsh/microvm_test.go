/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mikeb26/spotsh/cmd/spotsh/backend/aws/lambda/microvm"
	"github.com/mikeb26/spotsh/internal/config"
	"github.com/mikeb26/spotsh/provider/aws/ec2/spot"
)

func TestMicroVMDefaultAndSkipEditorOffline(t *testing.T) {
	c, _, out, errOut := newDispatchFixture(t)
	c.backends = registeredBackends(errOut)
	if len(c.backends) != 2 || c.backends[0].Provider.ID() != spot.ID || c.backends[1].Provider.ID() != microvm.ID {
		t.Fatal("backend registry must offer EC2 Spot first and Lambda MicroVM second")
	}
	if err := c.run([]string{"config", "--default-backend", string(microvm.ID)}); err != nil {
		t.Fatalf("setting the default with no AWS profile: %v", err)
	}
	assertConfigGlobal(t, config.Settings{DefaultProvider: microvm.ID})
	if err := c.run([]string{"--help"}); err != nil || !strings.Contains(out.String(), "Launch flags for "+string(microvm.ID)) {
		t.Fatalf("help after setting the MicroVM default: %v\n%s", err, out)
	}

	localMicroVMCLIEndpoint(t, func(w http.ResponseWriter, r *http.Request) {
		if action := r.FormValue("Action"); action != "DescribeRegions" {
			t.Errorf("unexpected request %s %s with action %q", r.Method, r.URL, action)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, `<DescribeRegionsResponse><regionInfo><item><regionName>us-east-1</regionName></item></regionInfo></DescribeRegionsResponse>`)
	})
	spotPath, err := config.ProviderPath(spot.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(spotPath), 0700); err != nil {
		t.Fatal(err)
	}
	const spotSettings = `{"DefaultRegion":"us-east-1","SecurityGroups":{"us-east-1":"sg-east"}}`
	if err := os.WriteFile(spotPath, []byte(spotSettings), 0600); err != nil {
		t.Fatal(err)
	}
	installConfigWireGuard(t)

	out.Reset()
	c.in = strings.NewReader("\n\nn\ny\n\ny\nc6a.large\n\n\n\n\n")
	if err := c.run([]string{"config"}); err != nil {
		t.Fatalf("skip the MicroVM editor and edit EC2 Spot: %v\n%s", err, out)
	}
	assertConfigGlobal(t, config.Settings{DefaultProvider: microvm.ID, DefaultOS: "amzn2023"})
	defaults, err := spot.LocalLaunchDefaults("us-east-1")
	if err != nil || len(defaults.InstanceTypes) != 1 || defaults.InstanceTypes[0] != "c6a.large" {
		t.Fatalf("edited Spot defaults = %+v, %v", defaults, err)
	}

	microVMPath, err := config.ProviderPath(microvm.ID)
	if err != nil {
		t.Fatal(err)
	}
	root, err := config.Dir()
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{microVMPath, filepath.Join(root, "microvms")} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("skipped MicroVM editor left %s: %v", path, err)
		}
	}
}

func TestMicroVMCommandsOffline(t *testing.T) {
	c, _, _, errOut := newDispatchFixture(t)
	c.backends = registeredBackends(errOut)
	c.checkUpgrade = nil
	const id = "mvm-active"
	const region = "us-east-1"
	const image = "arn:aws:lambda:us-east-1:123456789012:microvm-image:fixture"
	localMicroVMCLIEndpoint(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /2025-09-09/managed-microvm-images":
			fmt.Fprint(w, `{"items":[{"name":"al2023"}]}`)
		case "GET /2025-09-09/microvms/" + id:
			fmt.Fprintf(w, `{"microvmId":%q,"imageArn":%q,"state":"RUNNING"}`, id, image)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	root, err := config.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "microvms", region, id), 0700); err != nil {
		t.Fatal(err)
	}
	prefix := []string{"--backend", string(microvm.ID), "--region", region}
	for _, args := range [][]string{
		{"price"},
		{"vpn", "start", "--instance-id", id},
		{"image", "--instance-id", id, "--name", "capture"},
	} {
		if err := c.run(append(slices.Clone(prefix), args...)); !errors.Is(err, errors.ErrUnsupported) {
			t.Errorf("%v: got %v, want unsupported operation", args, err)
		}
	}
	for _, args := range [][]string{
		{"--backend", string(spot.ID), "launch", "--image-archive", "custom.zip"},
		{"--backend", string(microvm.ID), "launch", "--ami", "ami-123"},
		{"--backend", string(microvm.ID), "info", "--keys"},
		{"--backend", string(microvm.ID), "price", "--all-azs"},
	} {
		if err := c.run(args); err == nil || !strings.Contains(err.Error(), "flag provided but not defined") {
			t.Errorf("%v: got %v, want undefined flag error", args, err)
		}
	}

	archive := filepath.Join(t.TempDir(), "missing.zip")
	args := append(slices.Clone(prefix), "launch", "--image-archive", archive, "--os", "debian13")
	if err := c.run(args); !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), archive) {
		t.Fatalf("launch with an archive override: %v", err)
	}

	_, link, _ := mockCLIVPN(t)
	if err := os.WriteFile(link, nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_PROFILE", "missing-spotsh-test-profile")
	if err := c.run([]string{"--backend", string(microvm.ID), "--region", "all", "vpn", "stop"}); err != nil {
		t.Fatalf("offline VPN stop: %v", err)
	}
	if _, err := os.Stat(link); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("VPN stop left the local link: %v", err)
	}
}

func TestMicroVMLaunchFlagValidationOffline(t *testing.T) {
	c, _, _, errOut := newDispatchFixture(t)
	c.backends = registeredBackends(errOut)
	prefix := []string{"--backend", string(microvm.ID), "--region", "all", "launch"}
	type launchCase struct {
		flags []string
		err   string
	}
	for _, test := range []launchCase{
		{flags: []string{"--image-archive="}, err: "supply a file for --image-archive"},
		{flags: []string{"--image", "example-image", "--image-archive", "guest.zip"}, err: "choose one of --image and --image-archive"},
		{flags: []string{"--image-archive", "guest.zip", "--image="}, err: "choose one of --image and --image-archive"},
	} {
		err := c.run(append(slices.Clone(prefix), test.flags...))
		if err == nil || !strings.Contains(err.Error(), test.err) {
			t.Errorf("%v: got %v, want %q", test.flags, err, test.err)
		}
	}
	if err := c.run(append(slices.Clone(prefix), "--image", "example-image")); !errors.Is(err, errAggregateRegion) {
		t.Errorf("launch with a fresh flag set: got %v, want %v", err, errAggregateRegion)
	}
}

func localMicroVMCLIEndpoint(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	for name, value := range map[string]string{
		"AWS_PROFILE":                         "",
		"AWS_DEFAULT_PROFILE":                 "",
		"AWS_ACCESS_KEY_ID":                   "fixture-key",
		"AWS_SECRET_ACCESS_KEY":               "fixture-secret",
		"AWS_SESSION_TOKEN":                   "",
		"AWS_REGION":                          "us-east-1",
		"AWS_DEFAULT_REGION":                  "",
		"AWS_MAX_ATTEMPTS":                    "1",
		"AWS_IGNORE_CONFIGURED_ENDPOINT_URLS": "false",
		"AWS_ENDPOINT_URL":                    server.URL,
	} {
		t.Setenv(name, value)
	}
	for _, service := range []string{"EC2", "LAMBDA_MICROVMS", "STS", "S3", "IAM"} {
		t.Setenv("AWS_ENDPOINT_URL_"+service, server.URL)
	}
}
