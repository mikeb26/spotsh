/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider"
)

func TestMicroVMLaunchImageARNSelectionOffline(t *testing.T) {
	type scenario struct {
		name, wantID, versionStatus string
		explicit                    spotsh.ImageID
		wantErr                     error
	}
	for _, tc := range []scenario{
		{name: "explicit", explicit: testSharedImage, wantID: testSharedImage, versionStatus: "ACTIVE"},
		{name: "saved", wantID: testOwnedImage, versionStatus: "ACTIVE"},
		{name: "explicit inactive", explicit: testSharedImage, wantID: testSharedImage, versionStatus: "INACTIVE", wantErr: errImageUnavailable},
		{name: "saved inactive", wantID: testOwnedImage, versionStatus: "INACTIVE", wantErr: errImageUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := testImagesPath + "/" + tc.wantID
			var descriptions, versions atomic.Int32
			localLambda(t, func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch req.Method + " " + req.URL.Path {
				case "GET " + path:
					descriptions.Add(1)
					fmt.Fprintf(w, `{"imageArn":%q,"state":"CREATED","latestActiveImageVersion":"1"}`, tc.wantID)
				case "GET " + path + "/versions/1":
					versions.Add(1)
					fmt.Fprintf(w, `{"imageArn":%q,"imageVersion":"1","state":"SUCCESSFUL","status":%q}`, tc.wantID, tc.versionStatus)
				default:
					t.Errorf("unexpected request: %s %s", req.Method, req.URL)
					w.WriteHeader(http.StatusBadRequest)
				}
			})
			p := New()
			saveImageSettings(t, p, settings{Images: map[provider.RegionID]string{testRegion: testOwnedImage}})

			got, err := selectTestImage(t, t.Context(), p, tc.explicit, "")
			if !errors.Is(err, tc.wantErr) || (tc.wantErr == nil && got != tc.wantID) {
				t.Fatalf("select image = %q, %v, want ID %q or error %v", got, err, tc.wantID, tc.wantErr)
			}
			if reads, checked := descriptions.Load(), versions.Load(); reads != 1 || checked != 1 {
				t.Fatalf("describe requests = %d, version checks = %d, want one each", reads, checked)
			}
		})
	}
}

func TestMicroVMLaunchImageOverrideConflictOffline(t *testing.T) {
	localLambda(t, func(w http.ResponseWriter, req *http.Request) {
		t.Errorf("unexpected request: %s %s", req.Method, req.URL)
		w.WriteHeader(http.StatusBadRequest)
	})
	if _, err := selectTestImage(t, t.Context(), New(), testSharedImage, "custom.zip"); !errors.Is(err, errConflictingLaunchImage) {
		t.Fatalf("select image error = %v, want %v", err, errConflictingLaunchImage)
	}
}

type cancelWaiting struct {
	message string
	cancel  context.CancelFunc
}

func (w cancelWaiting) Write(data []byte) (int, error) {
	if strings.Contains(string(data), w.message) {
		w.cancel()
	}
	return len(data), nil
}

func TestMicroVMImageBuildCancellationOffline(t *testing.T) {
	api := newImageBuildAPI(t, bundledRecipeForTest(t))
	api.state = "CREATING"
	localLambda(t, api.serve)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p := New().WithProgress(cancelWaiting{message: "Waiting for Lambda", cancel: cancel})

	if _, err := selectTestImage(t, ctx, p, "", ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("select image error = %v, want context cancellation", err)
	}
	if reads := api.lookups.Load(); reads != 1 || api.uploads.Load() != 0 || api.starts.Load() != 0 {
		t.Fatalf("canceled wait sent %d reads, %d uploads and %d builds", reads, api.uploads.Load(), api.starts.Load())
	}
}

func TestMicroVMImageBuildLockOffline(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const image = testOwnedImage

	if file, err := lockBuild(ctx, "../escape", image, nil); err == nil {
		file.Close()
		t.Fatal("invalid region accepted")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("invalid region wrote to the config directory: %v, %v", entries, err)
	}

	first, err := lockBuild(ctx, testRegion, image, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if path, want := filepath.Dir(first.Name()), filepath.Join(dir, "spotsh", "microvms", testRegion); path != want {
		t.Fatalf("build lock directory = %s, want %s", path, want)
	}
	progress := cancelWaiting{message: "Waiting for another spotsh launch", cancel: cancel}
	if second, err := lockBuild(ctx, testRegion, image, progress); !errors.Is(err, context.Canceled) {
		if second != nil {
			second.Close()
		}
		t.Fatalf("lock error = %v, want context cancellation", err)
	}
}
