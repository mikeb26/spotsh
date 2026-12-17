/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
)

const (
	cliVMFirst        = "mvm-first"
	cliVMSecond       = "mvm-second"
	cliImagesPath     = "/2025-09-09/microvm-images"
	cliVMsPath        = "/2025-09-09/microvms"
	cliAccount        = "000000000000"
	cliEastImages     = "arn:aws:lambda:us-east-1:" + cliAccount + ":microvm-image:"
	cliExplicitImage  = cliEastImages + "existing"
	cliInventoryImage = "arn:aws:lambda:us-west-2:" + cliAccount + ":microvm-image:west"
)

type cliMicroVMCounts struct {
	recipeReads, buckets, roles, uploads, builds, launches, terminations int
}

type cliMicroVMSnapshot struct {
	counts                      cliMicroVMCounts
	recipe, firstKey, secondKey string
	secondReads                 int
}

type cliMicroVMAPI struct {
	t  *testing.T
	mu sync.Mutex

	cliMicroVMSnapshot
	firstState                         string
	bucket, artifact, roleARN, trust   string
	bucketPrivate, rolePolicyInstalled bool
	tags                               map[string]string
}

func (a *cliMicroVMAPI) snapshot() cliMicroVMSnapshot {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cliMicroVMSnapshot
}

func (a *cliMicroVMAPI) suspendFirst() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.firstState = "SUSPENDED"
}

func (a *cliMicroVMAPI) serve(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if r.Method == http.MethodPost && r.URL.Path == "/" {
		a.query(w, r)
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/2025-09-09/") {
		a.s3(w, r)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	path := r.Method + " " + r.URL.Path
	west := cliImagesPath + "/" + cliInventoryImage
	switch path {
	case "GET /2025-09-09/managed-microvm-images":
		fmt.Fprint(w, `{"items":[{"name":"al2023-1"}]}`)
	case "GET " + cliImagesPath:
		if strings.Contains(r.Header.Get("Authorization"), "/us-west-2/") {
			fmt.Fprintf(w, `{"items":[{"imageArn":%q,"name":"west","state":"CREATED","latestActiveImageVersion":"1"}]}`, cliInventoryImage)
		} else {
			fmt.Fprint(w, `{"items":[]}`)
		}
	case "GET " + west + "/versions/1":
		fmt.Fprintf(w, `{"imageArn":%q,"imageVersion":"1","resources":[{"minimumMemoryInMiB":512}]}`, cliInventoryImage)
	case "GET " + west + "/versions":
		fmt.Fprint(w, `{"items":[{"imageVersion":"1"}]}`)
	case "GET " + west + "/versions/1/builds":
		fmt.Fprint(w, `{"items":[{"buildId":"west-build"}]}`)
	case "GET " + west + "/versions/1/builds/west-build":
		fmt.Fprintf(w, `{"imageArn":%q,"imageVersion":"1","buildId":"west-build","snapshotBuild":{"diskSnapshotSizeInBytes":10,"memorySnapshotSizeInBytes":20}}`, cliInventoryImage)
	case "GET " + cliImagesPath + "/" + cliExplicitImage:
		fmt.Fprintf(w, `{"imageArn":%q,"state":"CREATED","latestActiveImageVersion":"1"}`, cliExplicitImage)
	case "GET " + cliImagesPath + "/" + cliExplicitImage + "/versions/1":
		fmt.Fprintf(w, `{"imageArn":%q,"imageVersion":"1","state":"SUCCESSFUL","status":"ACTIVE"}`, cliExplicitImage)
	case "POST " + cliImagesPath:
		a.build(w, r)
	case "POST " + cliVMsPath:
		a.launch(w, r)
	case "GET " + cliVMsPath + "/" + cliVMFirst:
		fmt.Fprintf(w, `{"microvmId":%q,"imageArn":%q,"state":%q}`, cliVMFirst, a.recipe, a.firstState)
	case "GET " + cliVMsPath + "/" + cliVMSecond:
		a.secondReads++
		fmt.Fprintf(w, `{"microvmId":%q,"imageArn":%q,"state":"RUNNING"}`, cliVMSecond, cliExplicitImage)
	case "DELETE " + cliVMsPath + "/" + cliVMFirst:
		a.counts.terminations++
		a.firstState = "TERMINATING"
	default:
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, cliImagesPath+"/"+cliEastImages+"spotsh-") {
			a.recipeImage(w, strings.TrimPrefix(r.URL.Path, cliImagesPath+"/"))
			return
		}
		a.unexpected(w, r)
	}
}

func (a *cliMicroVMAPI) recipeImage(w http.ResponseWriter, image string) {
	a.counts.recipeReads++
	if image != a.recipe && a.recipe != "" {
		a.t.Errorf("default recipe requested an unexpected image %q", image)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	a.recipe = image
	if a.counts.builds == 0 {
		w.Header().Set("X-Amzn-Errortype", "ResourceNotFoundException")
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"message":"image not created yet"}`)
		return
	}
	tags, err := json.Marshal(a.tags)
	if err != nil {
		a.t.Error(err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	fmt.Fprintf(w, `{"imageArn":%q,"name":%q,"state":"CREATED","tags":%s}`, image, strings.TrimPrefix(image, cliEastImages), tags)
}

func (a *cliMicroVMAPI) build(w http.ResponseWriter, r *http.Request) {
	type artifact struct{ URI string }
	type buildRequest struct {
		Name, BuildRoleArn string
		CodeArtifact       artifact
		Tags               map[string]string
	}
	var req buildRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil ||
		cliEastImages+req.Name != a.recipe || req.BuildRoleArn != a.roleARN ||
		req.CodeArtifact.URI != a.artifact || a.artifact == "" || !a.bucketPrivate || !a.rolePolicyInstalled {
		a.t.Errorf("invalid managed image build request or resources not ready: %v", err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	a.counts.builds++
	a.tags = req.Tags
	fmt.Fprintf(w, `{"imageArn":%q,"state":"CREATING"}`, a.recipe)
}

func (a *cliMicroVMAPI) launch(w http.ResponseWriter, r *http.Request) {
	type launchRequest struct{ ImageIdentifier, RunHookPayload string }
	var req launchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !strings.HasPrefix(req.RunHookPayload, "ssh-ed25519 ") {
		a.t.Errorf("invalid launch payload: %v", err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var id string
	switch req.ImageIdentifier {
	case a.recipe:
		if a.counts.builds != 1 {
			a.t.Error("bare launch must use the built image")
		}
		id, a.firstKey = cliVMFirst, req.RunHookPayload
	case cliExplicitImage:
		id, a.secondKey = cliVMSecond, req.RunHookPayload
	default:
		a.t.Errorf("launch with unexpected image %q", req.ImageIdentifier)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	a.counts.launches++
	fmt.Fprintf(w, `{"microvmId":%q,"state":"PENDING"}`, id)
}

func (a *cliMicroVMAPI) query(w http.ResponseWriter, r *http.Request) {
	action := r.FormValue("Action")
	var result string
	switch action {
	case "DescribeRegions":
		fmt.Fprint(w, `<DescribeRegionsResponse><regionInfo><item><regionName>us-east-1</regionName></item><item><regionName>us-west-2</regionName></item></regionInfo></DescribeRegionsResponse>`)
		return
	case "GetCallerIdentity":
		result = "<Account>" + cliAccount + "</Account><Arn>arn:aws:iam::" + cliAccount + ":user/test</Arn>"
	case "GetRole":
		if a.roleARN == "" {
			writeCLINoSuchEntity(w)
			return
		}
		result = fmt.Sprintf("<Role><Arn>%s</Arn><AssumeRolePolicyDocument>%s</AssumeRolePolicyDocument><Tags><member><Key>spotsh:managed-by</Key><Value>spotsh</Value></member></Tags></Role>", a.roleARN, url.PathEscape(a.trust))
	case "CreateRole":
		a.counts.roles++
		a.roleARN = "arn:aws:iam::" + cliAccount + ":role" + r.FormValue("Path") + r.FormValue("RoleName")
		a.trust = r.FormValue("AssumeRolePolicyDocument")
	case "GetRolePolicy":
		writeCLINoSuchEntity(w)
		return
	case "PutRolePolicy":
		a.rolePolicyInstalled = true
	default:
		a.unexpected(w, r)
		return
	}
	fmt.Fprintf(w, "<%sResponse><%sResult>%s</%sResult></%sResponse>", action, action, result, action, action)
}

func writeCLINoSuchEntity(w http.ResponseWriter) {
	w.WriteHeader(http.StatusNotFound)
	fmt.Fprint(w, "<ErrorResponse><Error><Code>NoSuchEntity</Code></Error></ErrorResponse>")
}

func (a *cliMicroVMAPI) s3(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimSuffix(r.URL.Path, "/")
	switch {
	case r.Method == http.MethodHead && a.bucket == "":
		w.WriteHeader(http.StatusNotFound)
	case r.Method == http.MethodPut && a.bucket == "" && strings.HasPrefix(path, "/spotsh-microvm-us-east-1-"):
		a.counts.buckets++
		a.bucket = path
	case r.Method == http.MethodHead && path == a.bucket:
		w.Header().Set("X-Amz-Bucket-Region", "us-east-1")
	case r.Method == http.MethodGet && path == a.bucket && r.URL.Query().Has("publicAccessBlock"):
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, "<Error><Code>NoSuchPublicAccessBlockConfiguration</Code></Error>")
	case r.Method == http.MethodPut && path == a.bucket && r.URL.Query().Has("publicAccessBlock"):
		a.bucketPrivate = true
	case r.Method == http.MethodPut && a.bucket != "" && strings.HasPrefix(path, a.bucket+"/spotsh/microvm/"):
		if n, err := io.Copy(io.Discard, r.Body); n == 0 || err != nil {
			a.t.Errorf("empty or incomplete archive upload: %v", err)
		}
		a.counts.uploads++
		a.artifact = "s3:/" + path
	default:
		a.unexpected(w, r)
	}
}

func (a *cliMicroVMAPI) unexpected(w http.ResponseWriter, r *http.Request) {
	a.t.Errorf("unexpected request: %s %s", r.Method, r.URL)
	w.WriteHeader(http.StatusBadRequest)
}
