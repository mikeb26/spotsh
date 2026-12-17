/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/lambdamicrovms"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider"
)

type imageBuildAPI struct {
	*resourceAPI
	*imageCreateAPI
	path              string
	state, owner      string
	firstMisses       chan struct{}
	lookups           atomic.Int32
	readAfterCreation atomic.Int32
}

func newImageBuildAPI(t *testing.T, recipe imageRecipe) *imageBuildAPI {
	resources := newResourceAPI(t, testRegion)
	return &imageBuildAPI{
		resourceAPI:    resources,
		imageCreateAPI: &imageCreateAPI{t: t, recipe: recipe, resources: resources.defaults, location: resources.location},
		path:           testImagesPath + "/" + resources.location.imageARN(recipe.name),
		owner:          "spotsh",
	}
}

func (a *imageBuildAPI) serve(w http.ResponseWriter, req *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	key := fmt.Sprintf("%s%x.zip", artifactPrefix, a.recipe.digest)
	switch req.Method + " " + req.URL.Path {
	case "GET " + a.path:
		a.describe(w, req)
	case "GET " + a.path + "/versions":
		io.WriteString(w, `{"items":[{"state":"FAILED","imageVersion":"1"}]}`)
	case "GET " + a.path + "/versions/1/builds":
		io.WriteString(w, `{"items":[{"buildState":"FAILED","stateReason":"package installation failed"}]}`)
	case "GET " + a.path + "/versions/1":
		io.WriteString(w, `{"state":"FAILED","stateReason":"guest initialization failed"}`)
	case "POST " + testImagesPath, "PUT /" + a.resources.Bucket + "/" + key:
		a.imageCreateAPI.serve(w, req)
	default:
		a.resourceAPI.serve(w, req)
	}
}

func (a *imageBuildAPI) describe(w http.ResponseWriter, req *http.Request) {
	lookup := a.lookups.Add(1)
	if a.firstMisses != nil && lookup <= 2 {
		// Both requests must see absence before either can take the lock.
		if lookup == 2 {
			close(a.firstMisses)
		}
		select {
		case <-a.firstMisses:
		case <-req.Context().Done():
			return
		}
		imageAPIError(w, http.StatusNotFound, "ResourceNotFoundException")
		return
	}
	state := a.state
	switch {
	case state == "CREATING" && lookup > 1:
		state = "CREATED"
	case state == "" && a.starts.Load() > 0:
		if a.readAfterCreation.Add(1) == 1 {
			// Create may succeed or conflict before the image is readable.
			imageAPIError(w, http.StatusNotFound, "ResourceNotFoundException")
			return
		}
		state = "CREATED"
	case state == "":
		imageAPIError(w, http.StatusNotFound, "ResourceNotFoundException")
		return
	}
	fmt.Fprintf(w, `{"imageArn":%q,"name":%q,"state":%q,"tags":{"spotsh:managed-by":%q,"spotsh:recipe-version":%q}`,
		a.imageCreateAPI.location.imageARN(a.recipe.name), a.recipe.name, state, a.owner, a.recipe.version)
	if state == "CREATE_FAILED" {
		io.WriteString(w, `,"latestFailedImageVersion":"1"`)
	}
	io.WriteString(w, "}")
}

func bundledRecipeForTest(t *testing.T) imageRecipe {
	t.Helper()
	recipe, err := defaultRecipe()
	if err != nil {
		t.Fatal(err)
	}
	return recipe
}

func TestMicroVMImageBuildProgressOffline(t *testing.T) {
	var output strings.Builder
	p := New()
	if p.WithProgress(&output) != p {
		t.Fatal("WithProgress must return the configured provider")
	}
	fmt.Fprint(p.progress, "building")
	p.WithProgress(nil)
	fmt.Fprint(p.progress, "silent")
	if got := output.String(); got != "building" {
		t.Fatalf("progress = %q, want only the message before disabling output", got)
	}
}

func TestMicroVMImageBuildSharesSetupOffline(t *testing.T) {
	recipe := bundledRecipeForTest(t)
	api := newImageBuildAPI(t, recipe)
	api.firstMisses = make(chan struct{})
	localLambda(t, api.serve)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cfg, err := regionalConfig(ctx, testRegion)
	if err != nil {
		t.Fatal(err)
	}
	var progress strings.Builder
	p := New().WithProgress(&progress)
	svc := lambdamicrovms.NewFromConfig(cfg)
	results := make(chan error, 2)
	want := api.resourceAPI.location.imageARN(recipe.name)
	selectImage := func() {
		got, err := p.selectImage(ctx, cfg, svc, "", "")
		if err == nil && got.String() != want {
			err = fmt.Errorf("unexpected image ARN %q", got.String())
		}
		results <- err
	}
	go selectImage()
	go selectImage()
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if uploads, builds := api.uploads.Load(), api.starts.Load(); uploads != 1 || builds != 1 {
		t.Fatalf("uploads = %d, builds = %d, want 1 of each", uploads, builds)
	}
	output := progress.String()
	remaining := output
	for _, step := range []string{
		"Performing one-time setup", "Creating S3 bucket", "Enabling S3 Block Public Access",
		"Creating IAM role", "Granting the build role access", "Uploading the MicroVM build archive",
		"Creating MicroVM image", "Waiting for Lambda", "MicroVM image is ready",
	} {
		var found bool
		_, remaining, found = strings.Cut(remaining, step)
		if !found || strings.Count(output, step) != 1 {
			t.Fatalf("expected one %q in build order, got:\n%s", step, output)
		}
	}
	if strings.Contains(output, api.resourceAPI.location.account) {
		t.Fatal("build progress included an AWS account ID")
	}

	got, err := p.selectImage(ctx, cfg, svc, "", "")
	if err != nil || got.String() != want {
		t.Fatalf("reuse image = %q, %v", got.String(), err)
	}
	if progress.String() != output || api.uploads.Load() != 1 || api.starts.Load() != 1 {
		t.Fatal("reusing the ready image triggered build activity")
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	for _, action := range []string{"CreateBucket", "CreateRole"} {
		var count int
		for _, request := range api.requests {
			if request == action {
				count++
			}
		}
		if count != 1 {
			t.Errorf("requests contained %d calls to %s, want 1", count, action)
		}
	}
}

func TestMicroVMImageBuildStatesOffline(t *testing.T) {
	type scenario struct {
		name, state, owner, reason string
		wrongRecipe                bool
		wantErr                    error
	}
	for _, tc := range []scenario{
		{name: "join", state: "CREATING", owner: "spotsh"},
		{name: "ready", state: "CREATED", owner: "spotsh"},
		{name: "foreign", state: "CREATED", owner: "other", wantErr: errImageRecipeCollision},
		{name: "same name, different recipe", state: "CREATED", owner: "spotsh", wrongRecipe: true, wantErr: errImageRecipeCollision},
		{name: "latest failure", state: "CREATE_FAILED", owner: "spotsh", reason: "guest initialization failed"},
		{name: "older failure response", state: "CREATION_FAILED", owner: "spotsh", reason: "package installation failed"},
		{name: "unavailable", state: "DELETING", owner: "spotsh", wantErr: errImageUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newImageBuildAPI(t, bundledRecipeForTest(t))
			api.state, api.owner = tc.state, tc.owner
			if tc.wrongRecipe {
				api.recipe.version += "-other"
			}
			localLambda(t, api.serve)
			var progress strings.Builder
			got, err := selectTestImage(t, t.Context(), New().WithProgress(&progress), "", "")
			switch {
			case tc.wantErr != nil:
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("select image error = %v, want %v", err, tc.wantErr)
				}
			case tc.reason != "":
				if err == nil || !strings.Contains(err.Error(), tc.reason) {
					t.Fatalf("select image error = %v, want %q", err, tc.reason)
				}
			case err != nil || got != api.resourceAPI.location.imageARN(api.recipe.name):
				t.Fatalf("select image = %q, %v", got, err)
			}
			if tc.state == "CREATING" {
				if strings.Count(progress.String(), "Waiting for Lambda") != 1 || strings.Count(progress.String(), "MicroVM image is ready") != 1 {
					t.Errorf("unexpected progress output: %q", progress.String())
				}
			} else if progress.Len() != 0 {
				t.Errorf("unexpected progress output: %q", progress.String())
			}
			api.mu.Lock()
			defer api.mu.Unlock()
			if !slices.Equal(api.requests, []string{"GetCallerIdentity"}) || api.uploads.Load() != 0 || api.starts.Load() != 0 {
				t.Fatalf("unexpected provisioning or build activity: %v", api.requests)
			}
		})
	}
}

func TestMicroVMCustomImageBuildOffline(t *testing.T) {
	archive := testRecipeArchive(t, "Dockerfile", "extra.txt")
	recipe, err := readRecipe("spotsh-custom", bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	api := newImageBuildAPI(t, recipe)
	api.resources = buildResources{Bucket: "custom-artifact-bucket", RoleARN: "arn:aws:iam::000000000000:role/custom-build-role"}
	api.defaults, api.bucket = api.resources, true
	localLambda(t, api.serve)

	path := filepath.Join(t.TempDir(), "custom.zip")
	if err := os.WriteFile(path, archive, 0600); err != nil {
		t.Fatal(err)
	}
	p := New()
	saveImageSettings(t, p, settings{
		Images: map[provider.RegionID]string{testRegion: testOwnedImage},
		Builds: map[string]map[provider.RegionID]buildResources{
			api.resourceAPI.location.accountKey(): {testRegion: api.resources},
		},
	})
	for range 2 {
		got, err := selectTestImage(t, t.Context(), p, "", path)
		if err != nil || got != api.resourceAPI.location.imageARN(recipe.name) {
			t.Fatalf("select custom image = %q, %v", got, err)
		}
	}
	if builds, uploads := api.starts.Load(), api.uploads.Load(); builds != 1 || uploads != 1 {
		t.Fatalf("custom builds = %d, uploads = %d, want 1 each", builds, uploads)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if want := []string{"GetCallerIdentity", "HeadBucket", "GetCallerIdentity"}; !slices.Equal(api.requests, want) {
		t.Fatalf("requests = %v, want %v", api.requests, want)
	}
}

func selectTestImage(t *testing.T, ctx context.Context, p *Provider, id spotsh.ImageID, archive string) (string, error) {
	t.Helper()
	cfg, err := regionalConfig(ctx, testRegion)
	if err != nil {
		t.Fatal(err)
	}
	a, err := p.selectImage(ctx, cfg, lambdamicrovms.NewFromConfig(cfg), id, archive)
	return a.String(), err
}

func saveImageSettings(t *testing.T, p *Provider, saved settings) {
	t.Helper()
	file, err := p.settingsFile()
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Save(saved); err != nil {
		t.Fatal(err)
	}
}
