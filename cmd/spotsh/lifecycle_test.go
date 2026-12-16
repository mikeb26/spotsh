/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/internal/config"
	"github.com/mikeb26/spotsh/provider"
	"github.com/mikeb26/spotsh/vpn"
)

type lifecycleProvider struct {
	*dispatchProvider
	calls     []string
	instance  spotsh.Instance
	lookupErr error
}

func (p *lifecycleProvider) ResolveRegion(_ context.Context, hint provider.RegionID) (provider.RegionID, error) {
	p.calls = append(p.calls, "resolve:"+string(hint))
	return "fixture-region", nil
}

func (p *lifecycleProvider) LookupInstance(_ context.Context, region provider.RegionID, id spotsh.InstanceID) (spotsh.Instance, error) {
	p.calls = append(p.calls, "lookup:"+string(region)+":"+string(id))
	return p.instance, p.lookupErr
}

type lifecycleInstance struct {
	spotsh.Instance
	id             spotsh.InstanceID
	p              *lifecycleProvider
	captureErr     error
	udpErr, sshErr error
	onTerminate    func() error
}

func (i *lifecycleInstance) ID() spotsh.InstanceID { return i.id }

func (i *lifecycleInstance) CreateImage(_ context.Context, name, desc string) (spotsh.Image, error) {
	i.p.calls = append(i.p.calls, fmt.Sprintf("capture:%s:%s:%s", i.ID(), name, desc))
	return capturedImage{}, i.captureErr
}

type capturedImage struct{ spotsh.Image }

func (capturedImage) ID() spotsh.ImageID { return "snapshot-captured" }

func newLifecycleCLI(t *testing.T) (cli, *lifecycleProvider, *bytes.Buffer) {
	t.Helper()
	c, base, out := newDispatchCLI(t, fmt.Sprintf(`{"DefaultProvider":%q}`, fixtureBackendID))
	p := &lifecycleProvider{dispatchProvider: base}
	c.backends[len(c.backends)-1].Provider = p
	return c, p, out
}

func TestImageCaptureOffline(t *testing.T) {
	for _, tt := range []struct {
		name, flags, capture string
		wantErr              error
	}{
		{name: "description omitted", flags: "--name snapshot", capture: "capture:native/path:snapshot:"},
		{name: "description supplied", flags: "--desc configured --name snapshot", capture: "capture:native/path:snapshot:configured"},
		{name: "missing name", wantErr: errMissingImageName},
		{name: "unsupported", flags: "--name snapshot", capture: "capture:native/path:snapshot:", wantErr: errors.ErrUnsupported},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, p, out := newLifecycleCLI(t)
			p.instance = &lifecycleInstance{p: p, id: "native/path", captureErr: tt.wantErr}
			c.checkUpgrade = func() bool {
				p.calls = append(p.calls, "upgrade")
				return false
			}
			args := append([]string{"--region", "hint", "image", "--instance-id", "native/path"}, strings.Fields(tt.flags)...)
			err := c.run(args)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("error = %v, want %v", err, tt.wantErr)
			}

			var wantCalls []string
			if tt.capture != "" {
				wantCalls = []string{"resolve:hint", "upgrade", "lookup:fixture-region:native/path", tt.capture}
			}
			if !slices.Equal(p.calls, wantCalls) {
				t.Fatalf("calls = %v, want %v", p.calls, wantCalls)
			}
			var wantOutput string
			if tt.wantErr == nil {
				wantOutput = "Created image snapshot-captured from instance native/path\n"
			}
			if got := out.String(); got != wantOutput {
				t.Fatalf("output = %q, want %q", got, wantOutput)
			}
		})
	}
}

func (i *lifecycleInstance) Terminate(context.Context) error {
	i.p.calls = append(i.p.calls, "terminate:"+string(i.ID()))
	return i.onTerminate()
}

func TestTerminateWithLocalSessionOffline(t *testing.T) {
	terminateErr := errors.New("termination failed")
	for _, tt := range []struct {
		name            string
		sessionID       spotsh.InstanceID
		foreignLink     bool
		wantTermination bool
		terminateErr    error
	}{
		{name: "matching session", sessionID: "native/path", wantTermination: true},
		{name: "termination error", sessionID: "native/path", wantTermination: true, terminateErr: terminateErr},
		{name: "unrelated session", sessionID: "another/path", wantTermination: true},
		{name: "cleanup failed", sessionID: "native/path", foreignLink: true},
		{name: "no session record", wantTermination: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, p, _ := newLifecycleCLI(t)
			c.checkUpgrade = nil
			path, link, log := mockCLIVPN(t)
			if err := os.WriteFile(link, nil, 0600); err != nil {
				t.Fatal(err)
			}
			if tt.sessionID != "" {
				file := config.File[vpn.Session]{Path: path}
				if err := file.Save(vpn.Session{ProviderID: fixtureBackendID, Region: "fixture-region", InstanceID: tt.sessionID}); err != nil {
					t.Fatal(err)
				}
			}
			if tt.foreignLink {
				t.Setenv("SPOTSH_TEST_MARK", "off")
			}
			checkFiles := func() {
				t.Helper()
				cleared := tt.sessionID == "native/path" && !tt.foreignLink
				for file, want := range map[string]bool{link: !cleared, path: !cleared && tt.sessionID != ""} {
					_, err := os.Stat(file)
					if want && err != nil || !want && !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("%s stat = %v, want present = %t", file, err, want)
					}
				}
				if tt.sessionID != "native/path" {
					if _, err := os.Stat(log); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("unrelated routing was inspected: %v", err)
					}
				}
			}
			p.instance = &lifecycleInstance{id: "native/path", p: p, onTerminate: func() error {
				checkFiles()
				return tt.terminateErr
			}}
			err := c.run([]string{"terminate", "--instance-id", "native/path"})
			if tt.wantTermination {
				if !errors.Is(err, tt.terminateErr) {
					t.Fatalf("terminate = %v, want %v", err, tt.terminateErr)
				}
			} else if err == nil || !strings.Contains(err.Error(), "restore local VPN routing") {
				t.Fatalf("terminate = %v, want local cleanup failure", err)
			}
			checkFiles()
			wantCalls := []string{"resolve:", "lookup:fixture-region:native/path"}
			if tt.wantTermination {
				wantCalls = append(wantCalls, "terminate:native/path")
			}
			if !slices.Equal(p.calls, wantCalls) {
				t.Fatalf("provider calls = %v, want %v", p.calls, wantCalls)
			}
		})
	}
}
