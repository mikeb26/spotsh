/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/internal/config"
	"github.com/mikeb26/spotsh/provider"
	"github.com/mikeb26/spotsh/ssh"
)

type connectionProvider struct {
	*dispatchProvider
	cancelOnList       context.CancelFunc
	calls              []string
	instances          []*connectionInstance
	listErr, lookupErr error
	launchOpts         spotsh.InstanceLaunchOptions
	launchArgs         provider.LaunchArgs
	dest               ssh.Destination
	prepareErr         error
}

func (p *connectionProvider) ResolveRegion(_ context.Context, hint provider.RegionID) (provider.RegionID, error) {
	p.calls = append(p.calls, "resolve:"+string(hint))
	return "fixture-region", nil
}

func (p *connectionProvider) ListInstances(_ context.Context, region provider.RegionID) ([]spotsh.Instance, error) {
	p.calls = append(p.calls, "list:"+string(region))
	var listed []spotsh.Instance
	for _, instance := range p.instances {
		listed = append(listed, instance)
	}
	if p.cancelOnList != nil {
		p.cancelOnList()
	}
	return listed, p.listErr
}

func (p *connectionProvider) LookupInstance(_ context.Context, region provider.RegionID, id spotsh.InstanceID) (spotsh.Instance, error) {
	p.calls = append(p.calls, "lookup:"+string(region)+":"+string(id))
	if p.lookupErr != nil {
		return nil, p.lookupErr
	}
	return &connectionInstance{p: p, id: id}, nil
}

func (p *connectionProvider) Launch(_ context.Context, region provider.RegionID, opts spotsh.InstanceLaunchOptions, args provider.LaunchArgs) (spotsh.Instance, error) {
	p.calls = append(p.calls, "launch:"+string(region))
	p.launchOpts, p.launchArgs = opts, args
	return &connectionInstance{p: p, id: "new"}, nil
}

type connectionInstance struct {
	spotsh.Instance
	p        *connectionProvider
	id       spotsh.InstanceID
	state    spotsh.InstanceState
	stateErr error
}

func (i *connectionInstance) ID() spotsh.InstanceID { return i.id }

func (i *connectionInstance) State() (spotsh.InstanceState, error) {
	i.p.calls = append(i.p.calls, "state:"+string(i.id))
	return i.state, i.stateErr
}

func (i *connectionInstance) PrepareSSH(context.Context) (ssh.Destination, error) {
	i.p.calls = append(i.p.calls, "prepare:"+string(i.id))
	return i.p.dest, i.p.prepareErr
}

func newConnectionCLI(t *testing.T, defaultOS string) (cli, *connectionProvider) {
	t.Helper()
	c, base, _ := newDispatchCLI(t, fmt.Sprintf(`{"DefaultProvider":%q,"DefaultOS":%q}`, fixtureBackendID, defaultOS))
	p := &connectionProvider{dispatchProvider: base}
	c.backends[len(c.backends)-1].Provider = p
	c.checkUpgrade = nil
	return c, p
}

func TestConnectSelectionOffline(t *testing.T) {
	incomplete := errors.New("second page failed")
	unreadable := errors.New("state unavailable")
	missing := errors.New("lookup failed")
	prepared := errors.New("stop after PrepareSSH")
	for _, tt := range []struct {
		name, command, defaultOS, legacyOS string
		states                             []spotsh.InstanceState
		cancelOnList                       bool
		listErr, lookupErr, stateErr       error
		wantCalls, wantMessage             string
		wantErr                            error
		wantOS                             spotsh.OperatingSystem
	}{
		{name: "empty", wantCalls: "list:fixture-region launch:fixture-region prepare:new", wantErr: prepared, wantOS: spotsh.DefaultOperatingSystem},
		{name: "ineligible with configured OS", defaultOS: "ubuntu24.04",
			states:    []spotsh.InstanceState{spotsh.InstanceStateStopped, spotsh.InstanceStateUnknown, spotsh.InstanceStateTerminated},
			wantCalls: "list:fixture-region state:1 state:2 state:3 launch:fixture-region prepare:new", wantErr: prepared, wantOS: spotsh.Ubuntu24_04},
		{name: "empty with legacy OS", legacyOS: "debian13", wantCalls: "list:fixture-region launch:fixture-region prepare:new", wantErr: prepared, wantOS: spotsh.Debian13},
		{name: "sole pending", states: []spotsh.InstanceState{spotsh.InstanceStatePending, spotsh.InstanceStateTerminating},
			wantCalls: "list:fixture-region state:1 state:2 prepare:1", wantErr: prepared},
		{name: "sole running", states: []spotsh.InstanceState{spotsh.InstanceStateStopping, spotsh.InstanceStateRunning},
			wantCalls: "list:fixture-region state:1 state:2 prepare:2", wantErr: prepared},
		{name: "suspended beats stopped", states: []spotsh.InstanceState{spotsh.InstanceStateStopped, spotsh.InstanceStateSuspended},
			wantCalls: "list:fixture-region state:1 state:2 prepare:2", wantErr: prepared},
		{name: "sole suspending", states: []spotsh.InstanceState{spotsh.InstanceStateSuspending},
			wantCalls: "list:fixture-region state:1 prepare:1", wantErr: prepared},
		{name: "canceled empty list", cancelOnList: true,
			wantCalls: "list:fixture-region", wantErr: context.Canceled},
		{name: "ambiguous", states: []spotsh.InstanceState{spotsh.InstanceStatePending, spotsh.InstanceStateTerminated, spotsh.InstanceStateRunning},
			wantCalls: "list:fixture-region state:1 state:2 state:3", wantErr: errAmbiguousInstances, wantMessage: "--instance-id:\n\t1\n\t3"},
		{name: "failed list", listErr: incomplete, wantCalls: "list:fixture-region", wantErr: incomplete},
		{name: "partial list", states: []spotsh.InstanceState{spotsh.InstanceStateRunning}, listErr: incomplete, wantCalls: "list:fixture-region", wantErr: incomplete},
		{name: "late state failure before launch", states: []spotsh.InstanceState{spotsh.InstanceStateTerminating, spotsh.InstanceStateUnknown},
			stateErr: unreadable, wantCalls: "list:fixture-region state:1 state:2", wantErr: unreadable},
		{name: "late state failure before reuse", states: []spotsh.InstanceState{spotsh.InstanceStatePending, spotsh.InstanceStateUnknown},
			stateErr: unreadable, wantCalls: "list:fixture-region state:1 state:2", wantErr: unreadable},
		{name: "late state failure before ambiguity", states: []spotsh.InstanceState{spotsh.InstanceStatePending, spotsh.InstanceStateRunning, spotsh.InstanceStateUnknown},
			stateErr: unreadable, wantCalls: "list:fixture-region state:1 state:2 state:3", wantErr: unreadable},
		{name: "ssh empty", command: "ssh", wantCalls: "list:fixture-region", wantErr: errNoInstances, wantMessage: "no spotsh instances in fixture-region"},
		{name: "scp empty", command: "scp -- -r", wantCalls: "list:fixture-region", wantErr: errNoInstances, wantMessage: "no spotsh instances in fixture-region"},
		{name: "ssh selects sole existing", command: "ssh", states: []spotsh.InstanceState{spotsh.InstanceStateStopped},
			wantCalls: "list:fixture-region prepare:1", wantErr: prepared},
		{name: "scp needs disambiguation", command: "scp", states: []spotsh.InstanceState{spotsh.InstanceStateRunning, spotsh.InstanceStateSuspended},
			wantCalls: "list:fixture-region", wantErr: errAmbiguousInstances, wantMessage: "--instance-id:\n\t1\n\t2"},
		{name: "exact SSH", command: "ssh --instance-id native/path", listErr: incomplete,
			wantCalls: "lookup:fixture-region:native/path prepare:native/path", wantErr: prepared},
		{name: "exact SCP", command: "scp --instance-id native/path", listErr: incomplete,
			wantCalls: "lookup:fixture-region:native/path prepare:native/path", wantErr: prepared},
		{name: "exact miss", command: "ssh --instance-id missing", lookupErr: missing,
			wantCalls: "lookup:fixture-region:missing", wantErr: missing},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, p := newConnectionCLI(t, tt.defaultOS)
			if tt.legacyOS != "" {
				global, err := config.GlobalFile()
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(global.Path); err != nil {
					t.Fatal(err)
				}
				path, err := config.LegacyPath()
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, fmt.Appendf(nil, `{"Os":%q}`, tt.legacyOS), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if tt.cancelOnList {
				ctx, cancel := context.WithCancel(c.ctx)
				t.Cleanup(cancel)
				c.ctx, p.cancelOnList = ctx, cancel
			}
			p.listErr, p.lookupErr, p.prepareErr = tt.listErr, tt.lookupErr, prepared
			for idx, state := range tt.states {
				instance := &connectionInstance{p: p, id: spotsh.InstanceID(fmt.Sprint(idx + 1)), state: state}
				if idx == len(tt.states)-1 {
					instance.stateErr = tt.stateErr
				}
				p.instances = append(p.instances, instance)
			}
			args := append([]string{"--region", "hint"}, strings.Fields(tt.command)...)
			if tt.legacyOS != "" {
				args = append([]string{"--backend", string(fixtureBackendID)}, args...)
			}

			err := c.run(args)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("error = %v, want %v", err, tt.wantErr)
			}
			if tt.wantMessage != "" && !strings.Contains(err.Error(), tt.wantMessage) {
				t.Fatalf("error = %v, want %q", err, tt.wantMessage)
			}
			wantCalls := strings.Fields("resolve:hint " + tt.wantCalls)
			if !slices.Equal(p.calls, wantCalls) {
				t.Fatalf("calls = %v, want %v", p.calls, wantCalls)
			}
			if slices.Contains(wantCalls, "launch:fixture-region") {
				if p.launchArgs != nil || p.launchOpts != (spotsh.InstanceLaunchOptions{OS: tt.wantOS}) {
					t.Fatalf("Launch options = %+v, provider args = %#v", p.launchOpts, p.launchArgs)
				}
			}
		})
	}
}

func TestConnectOptionsOffline(t *testing.T) {
	for _, args := range [][]string{
		{"--region", "all"},
		{"--region", "all", "ssh", "--instance-id", "exact"},
		{"--region", "all", "scp"},
		{"ssh", "--help"},
		{"scp", "--help"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			c, p := newConnectionCLI(t, "")
			want := errAggregateRegion
			if args[len(args)-1] == "--help" {
				want = flag.ErrHelp
			}
			if err := c.run(args); !errors.Is(err, want) {
				t.Fatalf("error = %v, want %v", err, want)
			}
			if len(p.calls) != 0 {
				t.Fatalf("unexpected provider calls = %v", p.calls)
			}
		})
	}
}

func recordOpenSSHClients(t *testing.T, clients ...string) (bin, record string) {
	t.Helper()
	bin = t.TempDir()
	script := "#!/bin/sh\nprintf '%s\\0' \"$@\" > \"$SPOTSH_CONNECT_ARGV\"\nexit 42\n"
	for _, client := range clients {
		if err := os.WriteFile(filepath.Join(bin, client), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	record = filepath.Join(bin, "argv")
	t.Setenv("PATH", bin)
	t.Setenv("SPOTSH_CONNECT_ARGV", record)
	return bin, record
}

func checkOpenSSHArgs(t *testing.T, record string, want []string) {
	t.Helper()
	data, err := os.ReadFile(record)
	if err != nil || string(data) != strings.Join(want, "\x00")+"\x00" {
		t.Fatalf("recorded argv = %q (%v), want %q", data, err, want)
	}
}

const handoffSSHPort = 2222

func TestConnectClientHandoffOffline(t *testing.T) {
	testBinary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	type handoffCase struct {
		mode, client, portFlag string
		args                   []string
	}
	for _, tt := range []handoffCase{
		{"bare", "ssh", "-p", []string{"--", "guest@192.0.2.22"}},
		{"ssh", "ssh", "-p", []string{"-o", "ProxyCommand='/helper path' 'literal %%h' 'quote'\\''s'", "--", "root@shell-alias", "uname", "-a"}},
		{"scp", "scp", "-P", []string{"-o", "ProxyCommand='/helper path' 'literal %%h' 'quote'\\''s'", "-rp", "guest@shell-alias:/guest@shell-alias", "./copy"}},
	} {
		t.Run(tt.mode, func(t *testing.T) {
			_, record := recordOpenSSHClients(t, tt.client)
			t.Setenv("SPOTSH_CONNECT_MODE", tt.mode)
			cmd := exec.CommandContext(t.Context(), testBinary, "-test.run=^TestConnectClientHandoffChild$")
			var stderr strings.Builder
			cmd.Stderr = &stderr
			output, err := cmd.Output()
			var exited *exec.ExitError
			if !errors.As(err, &exited) || exited.ExitCode() != 42 {
				t.Fatalf("exit = %v, want status 42 (stdout=%q, stderr=%q)", err, output, stderr.String())
			}
			if len(output) != 0 || !strings.HasPrefix(stderr.String(), "exec ["+tt.client+" ") {
				t.Fatalf("client handoff stdout=%q, stderr=%q", output, stderr.String())
			}
			want := append([]string{"-o", "ConnectTimeout=5", "-i", "/keys/test identity", tt.portFlag, fmt.Sprint(handoffSSHPort), "-o", "BatchMode=yes"}, tt.args...)
			checkOpenSSHArgs(t, record, want)
		})
	}
}

func TestConnectClientHandoffChild(t *testing.T) {
	mode := os.Getenv("SPOTSH_CONNECT_MODE")
	if mode == "" {
		return
	}
	c, p := newConnectionCLI(t, "")
	c.out, c.errOut = os.Stdout, os.Stderr
	p.dest = ssh.Destination{
		Host: "shell-alias", User: "guest", Port: handoffSSHPort, IdentityFile: "/keys/test identity",
		Options: []string{"BatchMode=yes"}, ProxyCommand: []string{"/helper path", "literal %h", "quote's"},
	}
	p.listErr = errors.New("exact lookup must bypass the list")
	var args []string
	switch mode {
	case "bare":
		p.listErr = nil
		p.dest.Host, p.dest.ProxyCommand = "192.0.2.22", nil
		p.instances = []*connectionInstance{{p: p, id: "running", state: spotsh.InstanceStateRunning}}
	case "ssh":
		args = []string{"ssh", "--instance-id", "native/path", "--user", "root", "--", "uname", "-a"}
	case "scp":
		args = []string{"scp", "--instance-id", "native/path", "--", "-rp", "{s}:/{s}", "./copy"}
	default:
		t.Fatalf("unknown connection mode %q", mode)
	}
	t.Fatalf("%s returned from client handoff: %v", mode, c.run(args))
}
