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
	"slices"
	"strings"
	"testing"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider"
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
	id         spotsh.InstanceID
	p          *lifecycleProvider
	captureErr error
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
