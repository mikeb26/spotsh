/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package provider_test

import (
	"context"
	"testing"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider"
)

type exampleLaunchArgs struct {
	size string
}

func (*exampleLaunchArgs) ProviderID() provider.ProviderID { return "example" }

type launchRequest struct {
	region provider.RegionID
	opts   spotsh.InstanceLaunchOptions
	args   provider.LaunchArgs
}

type launchRecorder struct {
	provider.Provider
	request launchRequest
}

func (p *launchRecorder) Launch(_ context.Context, region provider.RegionID, opts spotsh.InstanceLaunchOptions, args provider.LaunchArgs) (spotsh.Instance, error) {
	p.request = launchRequest{region: region, opts: opts, args: args}
	return nil, nil
}

func TestProviderLaunchArguments(t *testing.T) {
	const region provider.RegionID = "example-region"
	recorder := &launchRecorder{}
	var compute provider.Provider = recorder

	opts := spotsh.InstanceLaunchOptions{OS: spotsh.AmazonLinux2023}
	if _, err := compute.Launch(t.Context(), region, opts, nil); err != nil {
		t.Fatal(err)
	}
	if want := (launchRequest{region: region, opts: opts}); recorder.request != want {
		t.Fatalf("launch with defaults: got %+v, want %+v", recorder.request, want)
	}

	opts.ImageID = "example-image"
	args := &exampleLaunchArgs{size: "small"}
	if _, err := compute.Launch(t.Context(), region, opts, args); err != nil {
		t.Fatal(err)
	}
	if want := (launchRequest{region: region, opts: opts, args: args}); recorder.request != want {
		t.Fatalf("launch with typed arguments: got %+v, want %+v", recorder.request, want)
	}
}
