/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/lambdamicrovms"

	"github.com/mikeb26/spotsh/provider/aws/lambda/microvm/internal/ports"
)

func TestRetryConcurrentUploadAndNewRole(t *testing.T) {
	recipe, err := defaultRecipe()
	if err != nil {
		t.Fatal(err)
	}
	location := buildLocation{partition: "aws", account: "000000000000", region: testRegion}
	resources, err := location.resources(buildResources{})
	if err != nil {
		t.Fatal(err)
	}
	api := imageCreateAPI{t: t, location: location, resources: resources, recipe: recipe, retryPropagation: true}
	api.run(2)
}

func TestCreateImageFromCustomArchive(t *testing.T) {
	archive := testRecipeArchive(t, "Dockerfile", "extra.txt")
	recipe, err := readRecipe("custom", bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	location := buildLocation{partition: "aws-us-gov", account: "000000000000", region: "us-gov-west-1"}
	resources, err := location.resources(buildResources{
		Bucket:  "custom-artifact-bucket",
		RoleARN: "arn:aws-us-gov:iam::000000000000:role/custom-build-role",
	})
	if err != nil {
		t.Fatal(err)
	}
	api := imageCreateAPI{t: t, location: location, resources: resources, recipe: recipe}
	api.run(1)
}

type imageCreateAPI struct {
	t                *testing.T
	location         buildLocation
	resources        buildResources
	recipe           imageRecipe
	uploads, starts  atomic.Int32
	retryPropagation bool
}

func (a *imageCreateAPI) run(wantAttempts int32) {
	a.t.Helper()
	localLambda(a.t, a.serve)
	cfg, err := regionalConfig(a.t.Context(), a.location.region)
	if err != nil {
		a.t.Fatal(err)
	}
	var progress strings.Builder
	if err := a.recipe.create(a.t.Context(), cfg, lambdamicrovms.NewFromConfig(cfg), a.location, a.resources, &progress); err != nil {
		a.t.Fatal(err)
	}
	if strings.Count(progress.String(), "Uploading the MicroVM build archive") != 1 || strings.Count(progress.String(), "Creating MicroVM image") != 1 {
		a.t.Fatalf("unexpected progress: %s", progress.String())
	}
	if uploads, starts := a.uploads.Load(), a.starts.Load(); uploads != wantAttempts || starts != wantAttempts {
		a.t.Fatalf("uploads=%d starts=%d, want %d of each", uploads, starts, wantAttempts)
	}
}

func (a *imageCreateAPI) serve(w http.ResponseWriter, req *http.Request) {
	key := fmt.Sprintf("%s%x.zip", artifactPrefix, a.recipe.digest)
	switch req.Method + " " + req.URL.Path {
	case "PUT /" + a.resources.Bucket + "/" + key:
		a.upload(w, req)
	case "POST " + apiPath + "/microvm-images":
		a.start(w, req, "s3://"+a.resources.Bucket+"/"+key)
	default:
		a.t.Errorf("unexpected %s %s", req.Method, req.URL)
		w.WriteHeader(http.StatusBadRequest)
	}
}

func (a *imageCreateAPI) upload(w http.ResponseWriter, req *http.Request) {
	const checksum = "X-Amz-Checksum-Sha256"
	body, err := io.ReadAll(req.Body)
	digest := sha256.Sum256(body)
	if err != nil || !bytes.Equal(digest[:], a.recipe.digest) {
		a.t.Error("uploaded archive differs from the recipe archive", err)
	}
	if req.Header.Get(checksum) != base64.StdEncoding.EncodeToString(digest[:]) ||
		req.Header.Get("Content-Type") != "application/zip" || req.Header.Get("If-None-Match") != "*" {
		a.t.Error("incorrect archive checksum, content type, or conditional write header")
	}
	var owner string
	if a.resources.ManageBucket {
		owner = a.location.account
	}
	if req.Header.Get("X-Amz-Expected-Bucket-Owner") != owner {
		a.t.Error("incorrect expected bucket owner")
	}

	attempt := a.uploads.Add(1)
	if !a.retryPropagation {
		return
	}
	if attempt == 1 {
		w.WriteHeader(http.StatusConflict)
		io.WriteString(w, "<Error><Code>ConditionalRequestConflict</Code></Error>")
		return
	}
	w.WriteHeader(http.StatusPreconditionFailed)
	io.WriteString(w, "<Error><Code>PreconditionFailed</Code></Error>")
}

func (a *imageCreateAPI) start(w http.ResponseWriter, req *http.Request, uri string) {
	type codeArtifact struct{ URI string }
	type imageHooks struct{ Ready string }
	type microvmHooks struct {
		Run                 string
		RunTimeoutInSeconds int
	}
	type hooks struct {
		Port              int
		MicrovmImageHooks imageHooks
		MicrovmHooks      microvmHooks
	}
	type buildRequest struct {
		Name, BaseImageArn, BuildRoleArn, ClientToken string
		CodeArtifact                                  codeArtifact
		Tags                                          map[string]string
		Hooks                                         hooks
	}
	var build buildRequest
	if err := json.NewDecoder(req.Body).Decode(&build); err != nil {
		a.t.Error(err)
	}
	token := sha256.Sum256([]byte(a.recipe.name + "|" + uri + "|" + a.resources.RoleARN))
	base := fmt.Sprintf("arn:%s:lambda:%s:aws:microvm-image:al2023-1", a.location.partition, a.location.region)
	if build.Name != a.recipe.name || build.ClientToken != fmt.Sprintf("%x", token) || build.BaseImageArn != base ||
		build.BuildRoleArn != a.resources.RoleARN || build.CodeArtifact.URI != uri || a.uploads.Load() == 0 ||
		build.Tags[ownerTag] != "spotsh" || build.Tags[recipeTag] != a.recipe.version {
		a.t.Error("incorrect MicroVM image build identity, resources, or tags")
	}
	if build.Hooks.Port != ports.Hooks || build.Hooks.MicrovmImageHooks.Ready != "ENABLED" ||
		build.Hooks.MicrovmHooks.Run != "ENABLED" || build.Hooks.MicrovmHooks.RunTimeoutInSeconds != 60 {
		a.t.Errorf("incorrect MicroVM image build hooks: %+v", build.Hooks)
	}

	attempt := a.starts.Add(1)
	if a.retryPropagation && attempt == 1 {
		w.Header().Set("X-Amzn-Errortype", "ValidationException")
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"message":"Build role cannot be assumed by Lambda"}`)
		return
	}
	if !a.resources.ManageRole {
		w.Header().Set("X-Amzn-Errortype", "ConflictException")
		w.WriteHeader(http.StatusConflict)
		io.WriteString(w, `{"message":"Image creation is already in progress"}`)
		return
	}
	io.WriteString(w, `{"state":"CREATING"}`)
}
