/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mikeb26/spotsh/cmd/spotsh/backend"
	spotbackend "github.com/mikeb26/spotsh/cmd/spotsh/backend/aws/ec2/spot"
	"github.com/mikeb26/spotsh/internal/config"
	"github.com/mikeb26/spotsh/provider"
	"github.com/mikeb26/spotsh/provider/aws/ec2/spot"
)

type configTestProvider struct {
	provider.Provider
	id    provider.ProviderID
	calls *[]provider.ProviderID
	hint  provider.RegionID
	input io.Reader
	value string
}

func (p *configTestProvider) ID() provider.ProviderID { return p.id }

func (p *configTestProvider) Configure(_ context.Context, hint provider.RegionID, in io.Reader, out io.Writer) error {
	*p.calls = append(*p.calls, p.id)
	p.hint, p.input = hint, in
	if _, err := fmt.Fprintf(out, "Editing %s\n", p.id); err != nil {
		return err
	}
	input, ok := in.(*bufio.Reader)
	if !ok {
		return fmt.Errorf("expected a buffered reader, got %T", in)
	}
	value, err := input.ReadString('\n')
	p.value = strings.TrimSpace(value)
	return err
}

func TestConfigGlobalOnlyOffline(t *testing.T) {
	for _, test := range []struct {
		name, input string
		args        []string
		wantOS      string
	}{
		{name: "interactive", input: "debian13\n2\nq\n", args: []string{"--backend", "missing", "config"}, wantOS: "debian13"},
		{name: "setter", args: []string{"config", "--default-backend", string(fixtureBackendID)}, wantOS: "ubuntu24.04"},
	} {
		t.Run(test.name, func(t *testing.T) {
			c, fake, out := newDispatchCLI(t, `{"DefaultOS":"ubuntu24.04"}`)
			c.in = strings.NewReader(test.input)
			if err := c.run(test.args); err != nil {
				t.Fatalf("config: %v\n%s", err, out)
			}
			assertConfigGlobal(t, config.Settings{DefaultProvider: fixtureBackendID, DefaultOS: test.wantOS})
			path, err := config.ProviderPath(spot.ID)
			if err != nil {
				t.Fatal(err)
			}
			assertConfigFile(t, path, "{") // Skipping Spot leaves its malformed file intact.
			if len(fake.regions) != 0 {
				t.Fatalf("unexpected provider calls: %v", fake.regions)
			}
		})
	}
}

func TestConfigVisitsEditorsOffline(t *testing.T) {
	for _, test := range []struct {
		name, input string
		want        []provider.ProviderID
	}{
		{name: "skip recovered default", input: "\n\nn\ny\nfirst value\nn\n", want: []provider.ProviderID{"test/first"}},
		{name: "default first and shared input", input: "\ninvalid\n3\ny\nsecond value\nn\ny\nfirst value\n", want: []provider.ProviderID{"test/second", "test/first"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			c, _, out := newDispatchCLI(t, `{"DefaultProvider":"test/unavailable","DefaultOS":"debian13"}`)
			var calls []provider.ProviderID
			first := &configTestProvider{id: "test/first", calls: &calls}
			second := &configTestProvider{id: "test/second", calls: &calls}
			c.backends = []backend.Backend{spotbackend.New(), {Provider: first}, {Provider: second}}
			c.in = strings.NewReader(test.input)
			if err := c.run([]string{"--region", "edit-region", "config"}); err != nil {
				t.Fatalf("config: %v\n%s", err, out)
			}
			if !strings.Contains(out.String(), "Saved default backend test/unavailable is unavailable") ||
				!strings.Contains(out.String(), "Default backend [aws/ec2/spot]") {
				t.Fatalf("missing saved backend recovery:\n%s", out)
			}
			if !slices.Equal(calls, test.want) {
				t.Fatalf("edit order = %v, want %v", calls, test.want)
			}
			if first.value != "first value" || first.hint != "edit-region" {
				t.Fatalf("first editor got %q and region %q", first.value, first.hint)
			}
			if len(test.want) == 2 {
				if second.value != "second value" || second.hint != "edit-region" || second.input != first.input {
					t.Fatalf("second editor got %q and region %q, same input = %v", second.value, second.hint, second.input == first.input)
				}
				assertConfigGlobal(t, config.Settings{DefaultProvider: second.id, DefaultOS: "debian13"})
			} else {
				assertConfigGlobal(t, config.Settings{DefaultProvider: spot.ID, DefaultOS: "debian13"})
			}
		})
	}
}

func TestConfigAbortOffline(t *testing.T) {
	const original = `{"DefaultOS":"debian13","DefaultProvider":"test/shell"}`
	c, _, out := newDispatchCLI(t, original)
	global, err := config.GlobalFile()
	if err != nil {
		t.Fatal(err)
	}
	c.in = strings.NewReader("ubuntu24.04\n")
	if err := c.run([]string{"config"}); !errors.Is(err, io.EOF) {
		t.Fatalf("incomplete global editor: %v\n%s", err, out)
	}
	assertConfigFile(t, global.Path, original)
	if err := c.run([]string{"config", "--default-backend", "test/unknown"}); err == nil ||
		!strings.Contains(err.Error(), "unknown backend") {
		t.Fatalf("unknown setter backend: %v", err)
	}
	assertConfigFile(t, global.Path, original)

	configLoopbackEC2(t)
	path, err := config.ProviderPath(spot.ID)
	if err != nil {
		t.Fatal(err)
	}
	const spotOriginal = `{"DefaultRegion":"us-east-1","SecurityGroups":{"us-east-1":"sg-east"}}`
	if err := os.WriteFile(path, []byte(spotOriginal), 0600); err != nil {
		t.Fatal(err)
	}
	c.in = strings.NewReader("ubuntu24.04\n1\ny\n\ny\nc6a.large\n")
	if err := c.run([]string{"config"}); !errors.Is(err, io.EOF) ||
		!strings.Contains(err.Error(), "configure aws/ec2/spot") {
		t.Fatalf("incomplete Spot editor: %v\n%s", err, out)
	}
	assertConfigGlobal(t, config.Settings{DefaultProvider: spot.ID, DefaultOS: "ubuntu24.04"})
	assertConfigFile(t, path, spotOriginal)
	if strings.Contains(out.String(), "VPN client keys") {
		t.Fatalf("VPN setup ran after an aborted editor:\n%s", out)
	}
}

func TestConfigMigrationOrdersOffline(t *testing.T) {
	const shipped = `{"Os":"debian13","InstanceTypes":["c6a.large"],"SecurityGroups":{"us-east-1":"sg-east","us-west-2":"sg-west"},"KeyPairs":{"us-east-1":"old-east","us-west-2":"old-west"}}`
	for _, order := range []string{"global first", "Spot first"} {
		t.Run(order, func(t *testing.T) {
			c, _, out := newDispatchCLI(t, "")
			configLoopbackEC2(t)
			legacy, err := config.LegacyPath()
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(legacy, []byte(shipped), 0600); err != nil {
				t.Fatal(err)
			}
			path, err := config.ProviderPath(spot.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			global, err := config.GlobalFile()
			if err != nil {
				t.Fatal(err)
			}

			if order == "global first" {
				c.in = strings.NewReader("ubuntu24.04\n\nn\nn\n")
				if err := c.run([]string{"config"}); err != nil {
					t.Fatalf("global-only migration: %v\n%s", err, out)
				}
				assertConfigGlobal(t, config.Settings{DefaultProvider: spot.ID, DefaultOS: "ubuntu24.04"})
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("Spot settings after global-only save: %v", err)
				}
				calls := []provider.ProviderID{}
				fake := &configTestProvider{id: fixtureBackendID, calls: &calls}
				c.backends[1].Provider = fake
				installConfigWireGuard(t)
				c.in = strings.NewReader("\n\ny\nus-east-1\n\ny\nnew-east\n\n\n\ny\nnext editor\n")
				if err := c.run([]string{"--region", "us-east-1", "config"}); err != nil {
					t.Fatalf("Spot migration: %v\n%s", err, out)
				}
				if fake.value != "next editor" || fake.hint != "us-east-1" {
					t.Fatalf("following editor got %q and region %q", fake.value, fake.hint)
				}
				assertConfigFile(t, filepath.Join(filepath.Dir(legacy), "wg.public.key"), "test-public-key\n")
			} else {
				input := strings.NewReader("us-east-1\n\ny\nnew-east\n\n\n\n")
				if err := spot.New().Configure(t.Context(), "us-east-1", input, out); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(out.String(), "failed to set up VPN client keys") {
					t.Fatalf("missing best-effort VPN setup warning:\n%s", out)
				}
				if _, err := os.Stat(global.Path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("global settings after Spot-only save: %v", err)
				}
				assertConfigGlobal(t, config.Settings{DefaultOS: "debian13"})
				before, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if err := c.run([]string{"config", "--default-backend", string(fixtureBackendID)}); err != nil {
					t.Fatal(err)
				}
				assertConfigGlobal(t, config.Settings{DefaultProvider: fixtureBackendID, DefaultOS: "debian13"})
				assertConfigFile(t, path, string(before))
			}

			defaults, err := spot.LocalLaunchDefaults("us-east-1")
			if err != nil || defaults.KeyPair != "new-east" || defaults.SecurityGroupId != "sg-east" {
				t.Fatalf("edited east settings = %+v, %v", defaults, err)
			}
			defaults, err = spot.LocalLaunchDefaults("us-west-2")
			if err != nil || defaults.KeyPair != "old-west" || defaults.SecurityGroupId != "sg-west" {
				t.Fatalf("preserved west settings = %+v, %v", defaults, err)
			}
			assertConfigFile(t, legacy, shipped)
		})
	}
}

func installConfigWireGuard(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	const wg = `#!/bin/sh
test -f "$XDG_CONFIG_HOME/spotsh/providers/aws/ec2/spot.json" || exit 1
case "$1" in
  genkey) printf 'test-private-key\n' ;;
  pubkey) read -r key && test "$key" = test-private-key && printf 'test-public-key\n' ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "wg"), []byte(wg), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
}

func configLoopbackEC2(t *testing.T) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch action := r.FormValue("Action"); action {
		case "DescribeRegions":
			fmt.Fprint(w, `<DescribeRegionsResponse><regionInfo><item><regionName>us-east-1</regionName></item></regionInfo></DescribeRegionsResponse>`)
		case "DescribeKeyPairs":
			fmt.Fprint(w, `<DescribeKeyPairsResponse><keySet><item><keyName>new-east</keyName><keyPairId>key-1</keyPairId></item></keySet></DescribeKeyPairsResponse>`)
		default:
			t.Errorf("unexpected EC2 action %q", action)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_ACCESS_KEY_ID", "config-test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "config-test")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_REGION", "")
	t.Setenv("AWS_DEFAULT_REGION", "")
	t.Setenv("AWS_ENDPOINT_URL_EC2", server.URL)
	t.Setenv("PATH", t.TempDir())
}

func assertConfigGlobal(t *testing.T, want config.Settings) {
	t.Helper()
	file, err := config.GlobalFile()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := file.Load(); err != nil || got != want {
		t.Fatalf("global settings = %+v, %v, want %+v", got, err, want)
	}
}

func assertConfigFile(t *testing.T, path, want string) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Fatalf("%s = %q, %v, want %q", path, got, err, want)
	}
}

func newDispatchCLI(t *testing.T, saved string) (cli, *dispatchProvider, *bytes.Buffer) {
	t.Helper()
	c, fake, out, _ := newDispatchFixture(t)
	path, err := config.ProviderPath(spot.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if saved != "" {
		global, err := config.GlobalFile()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(global.Path, []byte(saved), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return c, fake, out
}
