/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider"
)

const testVMsPath = apiPath + "/microvms"

type runMicrovmRequest struct {
	ImageIdentifier, RunHookPayload, ClientToken string
	IngressNetworkConnectors                     []string
	IdlePolicy                                   launchIdlePolicy
}

type launchIdlePolicy struct {
	AutoResumeEnabled        bool
	MaxIdleDurationSeconds   int
	SuspendedDurationSeconds int
}

type launchAPI struct {
	t     *testing.T
	image string
	next  http.HandlerFunc
	runs  atomic.Int32
	keys  sync.Map
}

func (a *launchAPI) serve(w http.ResponseWriter, req *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	route := req.Method + " " + req.URL.Path
	if a.next != nil && route != "POST "+testVMsPath {
		a.next(w, req)
		return
	}
	switch route {
	case "POST " + testVMsPath:
		var launch runMicrovmRequest
		if err := json.NewDecoder(req.Body).Decode(&launch); err != nil {
			a.t.Errorf("decode launch: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		connectors := []string{"arn:aws:lambda:us-east-1:aws:network-connector:aws-network-connector:HTTP_INGRESS"}
		if launch.ImageIdentifier != a.image || launch.ClientToken == "" ||
			!slices.Equal(launch.IngressNetworkConnectors, connectors) ||
			launch.IdlePolicy != (launchIdlePolicy{true, 900, 1800}) {
			a.t.Errorf("unexpected launch request for image %q, ingress %v, idle policy %+v",
				launch.ImageIdentifier, launch.IngressNetworkConnectors, launch.IdlePolicy)
		}
		id := fmt.Sprintf("mvm-%d", a.runs.Add(1))
		a.keys.Store(spotsh.InstanceID(id), launch.RunHookPayload)
		fmt.Fprintf(w, `{"microvmId":%q,"state":"PENDING"}`, id)
	case "GET " + testImagesPath + "/" + a.image:
		fmt.Fprintf(w, `{"imageArn":%q,"state":"CREATED","latestActiveImageVersion":"1"}`, a.image)
	case "GET " + testImagesPath + "/" + a.image + "/versions/1":
		fmt.Fprintf(w, `{"imageArn":%q,"imageVersion":"1","state":"SUCCESSFUL","status":"ACTIVE"}`, a.image)
	default:
		a.t.Errorf("unexpected launch request %s %s", req.Method, req.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
	}
}

func (a *launchAPI) registeredKey(t *testing.T, id spotsh.InstanceID) string {
	t.Helper()
	dir, err := managedInstanceDir(testRegion, id)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "identity")
	for name, mode := range map[string]os.FileMode{dir: 0700, path: 0600} {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != mode {
			t.Errorf("%s has mode %04o, want %04o", filepath.Base(name), info.Mode().Perm(), mode)
		}
	}
	private, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.ParsePrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	if signer.PublicKey().Type() != ssh.KeyAlgoED25519 {
		t.Fatal("launch identity is not Ed25519")
	}
	actual := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
	if want, _ := a.keys.Load(id); actual != want {
		t.Fatalf("registered identity for %s differs from its run hook key", id)
	}
	return actual
}

func TestMicroVMLaunchConcurrentCustomBuildOffline(t *testing.T) {
	archive := testRecipeArchive(t, "Dockerfile", "extra.txt")
	recipe, err := readRecipe("spotsh-custom", bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	build := newImageBuildAPI(t, recipe)
	build.firstMisses = make(chan struct{})
	args := NewLaunchArgs()
	args.ImageArchive = filepath.Join(t.TempDir(), "custom.zip")
	if err := os.WriteFile(args.ImageArchive, archive, 0600); err != nil {
		t.Fatal(err)
	}

	image := build.resourceAPI.location.imageARN(recipe.name)
	api := &launchAPI{t: t, image: image}
	api.next = func(w http.ResponseWriter, req *http.Request) {
		if id, ok := strings.CutPrefix(req.URL.Path, testVMsPath+"/"); ok && req.Method == http.MethodGet {
			dir, err := managedInstanceDir(testRegion, spotsh.InstanceID(id))
			if err != nil {
				t.Error(err)
			} else if _, err := os.Stat(filepath.Join(dir, "identity")); err != nil {
				t.Errorf("startup began before registering %s: %v", id, err)
			}
			fmt.Fprintf(w, `{"microvmId":%q,"imageArn":%q,"state":"RUNNING"}`, id, image)
			return
		}
		build.serve(w, req)
	}
	localLambda(t, api.serve)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	p := New()
	saveImageSettings(t, p, settings{Images: map[provider.RegionID]string{testRegion: testOwnedImage}})
	type result struct {
		inst spotsh.Instance
		err  error
	}
	results := make(chan result, 2)
	for range 2 {
		go func() {
			inst, err := p.Launch(ctx, testRegion, spotsh.InstanceLaunchOptions{}, args)
			results <- result{inst, err}
		}()
	}
	keys := make(map[string]spotsh.InstanceID)
	for range 2 {
		got := <-results
		if got.err != nil || got.inst == nil || got.inst.SourceImageID() != spotsh.ImageID(image) {
			t.Fatalf("launch = %+v, %v", got.inst, got.err)
		}
		state, err := got.inst.State()
		if err != nil || state != spotsh.InstanceStateRunning {
			t.Fatalf("state = %q, %v", state, err)
		}
		id := got.inst.ID()
		key := api.registeredKey(t, id)
		if oldID, exists := keys[key]; exists {
			t.Errorf("launches %s and %s shared a key", oldID, id)
		}
		keys[key] = id
	}
	if api.runs.Load() != 2 || build.uploads.Load() != 1 || build.starts.Load() != 1 {
		t.Errorf("runs = %d, uploads = %d, builds = %d", api.runs.Load(), build.uploads.Load(), build.starts.Load())
	}
	checkLaunchRecords(t, "mvm-1", "mvm-2")
}

func TestMicroVMLaunchBuildFailureOffline(t *testing.T) {
	for _, name := range []string{"failed", "canceled"} {
		t.Run(name, func(t *testing.T) {
			recipe := bundledRecipeForTest(t)
			build := newImageBuildAPI(t, recipe)
			if name == "failed" {
				build.state = "CREATE_FAILED"
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			api := &launchAPI{t: t, image: build.resourceAPI.location.imageARN(recipe.name)}
			api.next = func(w http.ResponseWriter, req *http.Request) {
				if name == "canceled" && req.URL.Path == build.path && build.starts.Load() > 0 {
					cancel()
					return
				}
				build.serve(w, req)
			}
			localLambda(t, api.serve)
			inst, err := New().Launch(ctx, testRegion, spotsh.InstanceLaunchOptions{}, nil)
			if inst != nil || api.runs.Load() != 0 {
				t.Fatalf("launch after %s build = %+v, %v, runs = %d", name, inst, err, api.runs.Load())
			}
			if name == "canceled" {
				if !errors.Is(err, context.Canceled) || build.starts.Load() != 1 {
					t.Fatalf("build cancellation = %v (builds started: %d)", err, build.starts.Load())
				}
			} else if err == nil || !strings.Contains(err.Error(), "guest initialization failed") {
				t.Fatalf("build failure = %v", err)
			}
			checkLaunchRecords(t)
		})
	}
}

func TestMicroVMLaunchStartupOffline(t *testing.T) {
	type scenario struct {
		name, wantError string
		state           spotsh.InstanceState
		delayed         bool
	}
	for _, tc := range []scenario{
		{name: "delayed visibility and pending", state: spotsh.InstanceStateSuspended, delayed: true},
		{name: "run hook failed", state: spotsh.InstanceStateTerminated, wantError: "run hook failed"},
		{name: "lookup denied", state: spotsh.InstanceStatePending, wantError: "AccessDeniedException"},
		{name: "startup canceled", state: spotsh.InstanceStatePending, wantError: "context canceled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var reads atomic.Int32
			api := &launchAPI{t: t, image: testSharedImage}
			localLambda(t, func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodGet || req.URL.Path != testVMsPath+"/mvm-1" {
					api.serve(w, req)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				read := reads.Add(1)
				switch {
				case tc.delayed && read == 1:
					imageAPIError(w, http.StatusNotFound, "ResourceNotFoundException")
				case tc.delayed && read == 2:
					io.WriteString(w, `{"microvmId":"mvm-1","state":"PENDING"}`)
				case tc.delayed:
					fmt.Fprintf(w, `{"microvmId":"mvm-1","imageArn":%q,"state":"SUSPENDED"}`, testOwnedImage)
				case tc.name == "lookup denied":
					imageAPIError(w, http.StatusForbidden, tc.wantError)
				case tc.name == "startup canceled":
					cancel()
					io.WriteString(w, `{"microvmId":"mvm-1","state":"PENDING"}`)
				default:
					io.WriteString(w, `{"microvmId":"mvm-1","state":"TERMINATED","stateReason":"run hook failed"}`)
				}
			})
			var defaults *LaunchArgs
			inst, err := New().Launch(ctx, testRegion, spotsh.InstanceLaunchOptions{ImageID: testSharedImage}, defaults)
			checkLaunchResult(t, inst, err, tc.wantError)
			state, stateErr := inst.State()
			if stateErr != nil || state != tc.state {
				t.Fatalf("startup state = %q, %v, want %q", state, stateErr, tc.state)
			}
			if tc.delayed && (reads.Load() != 3 || inst.SourceImageID() != testOwnedImage) {
				t.Fatalf("startup confirmation made %d reads, observed image %q", reads.Load(), inst.SourceImageID())
			}
			api.registeredKey(t, inst.ID())
			checkLaunchRecords(t, "mvm-1")
		})
	}
}

func TestMicroVMLaunchImmediateResponseOffline(t *testing.T) {
	type scenario struct {
		name, stateReason string
		id                spotsh.InstanceID
		state             string
		wantErr           error
	}
	for _, tc := range []scenario{
		{name: "terminal response", id: "mvm-1", state: "TERMINATED", stateReason: "run hook failed"},
		{name: "invalid ID", id: "../mvm-1", state: "PENDING", wantErr: errInvalidInstanceID},
		{name: "missing ID", state: "PENDING", wantErr: errInvalidInstanceID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := &launchAPI{t: t, image: testSharedImage}
			localLambda(t, func(w http.ResponseWriter, req *http.Request) {
				if req.Method == http.MethodPost && req.URL.Path == testVMsPath {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprintf(w, `{"microvmId":%q,"state":%q,"stateReason":%q}`, tc.id, tc.state, tc.stateReason)
					return
				}
				api.serve(w, req)
			})
			inst, err := New().Launch(t.Context(), testRegion, spotsh.InstanceLaunchOptions{ImageID: testSharedImage}, nil)
			if tc.wantErr == nil {
				checkLaunchResult(t, inst, err, tc.stateReason)
				checkLaunchRecords(t, "mvm-1")
				return
			}
			if inst == nil || inst.ID() != tc.id || !errors.Is(err, tc.wantErr) ||
				!strings.Contains(err.Error(), string(tc.id)) || !strings.Contains(err.Error(), testRegion) {
				t.Fatalf("launch = %+v, %v, want %v with ID %q and region", inst, err, tc.wantErr, tc.id)
			}
			checkLaunchRecords(t)
		})
	}
}

func TestMicroVMLaunchRegistrationRollbackOffline(t *testing.T) {
	type scenario struct {
		name, wantError string
		deny, conflict  bool
	}
	for _, tc := range []scenario{
		{name: "accepted", wantError: "termination accepted"},
		{name: "already terminating", wantError: "termination accepted", conflict: true},
		{name: "denied", wantError: "manually after rollback failed", deny: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var terminated atomic.Int32
			api := &launchAPI{t: t, image: testSharedImage}
			localLambda(t, func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch req.Method + " " + req.URL.Path {
				case "DELETE " + testVMsPath + "/mvm-1":
					terminated.Add(1)
					switch {
					case tc.deny:
						imageAPIError(w, http.StatusForbidden, "AccessDeniedException")
					case tc.conflict:
						imageAPIError(w, http.StatusConflict, "ConflictException")
					}
				case "GET " + testVMsPath + "/mvm-1":
					if !tc.conflict {
						t.Error("startup read after registration failed")
					}
					io.WriteString(w, `{"microvmId":"mvm-1","state":"TERMINATING"}`)
				default:
					api.serve(w, req)
				}
			})
			dir, err := instanceDir(testRegion, "mvm-1")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			inst, err := New().Launch(t.Context(), testRegion, spotsh.InstanceLaunchOptions{ImageID: testSharedImage}, nil)
			checkLaunchResult(t, inst, err, tc.wantError)
			if !errors.Is(err, os.ErrExist) || terminated.Load() != 1 {
				t.Errorf("failed launch = %v, rollback termination requests = %d", err, terminated.Load())
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 0 {
				t.Fatalf("existing record changed: %v, %v", entries, err)
			}
			checkLaunchRecords(t, "mvm-1")
		})
	}
}

type foreignLaunchArgs struct{}

func (foreignLaunchArgs) ProviderID() provider.ProviderID { return ID }

func TestMicroVMLaunchArgumentMismatchOffline(t *testing.T) {
	var requests atomic.Int32
	localLambda(t, func(w http.ResponseWriter, req *http.Request) {
		requests.Add(1)
		t.Errorf("unexpected launch request %s %s", req.Method, req.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
	})
	inst, err := New().Launch(t.Context(), testRegion, spotsh.InstanceLaunchOptions{}, foreignLaunchArgs{})
	if inst != nil || !errors.Is(err, errLaunchArgsType) || requests.Load() != 0 {
		t.Fatalf("launch with foreign arguments = %+v, %v, requests = %d", inst, err, requests.Load())
	}
}

func checkLaunchResult(t *testing.T, inst spotsh.Instance, err error, wantError string) {
	t.Helper()
	if inst == nil || inst.ID() != "mvm-1" {
		t.Fatalf("launch instance = %+v, %v", inst, err)
	}
	if wantError == "" {
		if err != nil {
			t.Fatal(err)
		}
	} else if err == nil || !strings.Contains(err.Error(), wantError) ||
		!strings.Contains(err.Error(), string(inst.ID())) || !strings.Contains(err.Error(), testRegion) {
		t.Fatalf("launch error = %v, want %q with ID and region", err, wantError)
	}
}

func checkLaunchRecords(t *testing.T, ids ...string) {
	t.Helper()
	dir, err := regionalDir(testRegion)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) && len(ids) == 0 {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, entry := range entries {
		if entry.IsDir() {
			got = append(got, entry.Name())
		}
	}
	if !slices.Equal(got, ids) {
		t.Fatalf("regional directories = %v, want %v", got, ids)
	}
}
