/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mikeb26/spotsh"
)

func TestMicroVMImageStorageInventoryOffline(t *testing.T) {
	var versions, builds, details atomic.Int32
	localLambda(t, func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		path := testImagesPath + "/" + testOwnedImage + "/versions"
		token := req.URL.Query().Get("nextToken")
		switch {
		case req.Method != http.MethodGet:
			t.Errorf("unexpected storage request %s %s", req.Method, req.URL)
			w.WriteHeader(http.StatusBadRequest)
		case req.URL.Path == testImagesPath:
			fmt.Fprintf(w, `{"items":[{"imageArn":%q,"latestActiveImageVersion":"7"}]}`, testOwnedImage)
		case req.URL.Path == path+"/7":
			fmt.Fprintf(w, `{"imageArn":%q,"imageVersion":"7","resources":[{"minimumMemoryInMiB":512}]}`, testOwnedImage)
		case req.URL.Path == path && token == "":
			versions.Add(1)
			io.WriteString(w, `{"items":[{"imageVersion":"7"},{"imageVersion":"5","state":"DELETED"}],"nextToken":"versions2"}`)
		case req.URL.Path == path && token == "versions2":
			versions.Add(1)
			io.WriteString(w, `{"items":[{"imageVersion":"7"},{"imageVersion":"6","status":"INACTIVE"}]}`)
		case req.URL.Path == path+"/7/builds" && token == "":
			builds.Add(1)
			io.WriteString(w, `{"items":[{"buildId":"a"},{"buildId":"failed","buildState":"FAILED"}],"nextToken":"builds2"}`)
		case req.URL.Path == path+"/7/builds" && token == "builds2":
			builds.Add(1)
			io.WriteString(w, `{"items":[{"buildId":"a"},{"buildId":"b"},{"buildId":"pending","buildState":"PENDING"}]}`)
		case req.URL.Path == path+"/6/builds":
			builds.Add(1)
			io.WriteString(w, `{"items":[{"buildId":"a"}]}`)
		case req.URL.Path == path+"/7/builds/a" || req.URL.Path == path+"/7/builds/b" || req.URL.Path == path+"/6/builds/a":
			details.Add(1)
			parts := strings.Split(strings.TrimPrefix(req.URL.Path, path+"/"), "/")
			writeStorageBuild(w, testOwnedImage, parts[0], parts[2],
				`{"diskSnapshotSizeInBytes":3221225472,"memorySnapshotSizeInBytes":1073741824,"codeInstallSizeInBytes":1000}`)
		default:
			t.Errorf("unexpected storage request %s %s", req.Method, req.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	images, err := New().ListImages(t.Context(), testRegion)
	if err != nil || len(images) != 1 {
		t.Fatalf("ListImages = %v, %v", images, err)
	}
	assertImageCapacities(t, images[0], 10<<30, 12<<30)
	if versions.Load() != 2 || builds.Load() != 3 || details.Load() != 3 {
		t.Errorf("fetched %d version pages, %d build pages, %d builds, want 2, 3, 3", versions.Load(), builds.Load(), details.Load())
	}
}

func writeStorageBuild(w http.ResponseWriter, arn, version, id, snapshot string) {
	fmt.Fprintf(w, `{"imageArn":%q,"imageVersion":%q,"buildId":%q,"snapshotBuild":%s}`, arn, version, id, snapshot)
}

func assertImageCapacities(t *testing.T, image spotsh.Image, max, used uint64) {
	t.Helper()
	if bytes, err := image.MaxCapacity(); bytes != max || err != nil {
		t.Errorf("MaxCapacity = %d, %v, want %d, nil", bytes, err, max)
	}
	if bytes, err := image.UsedCapacity(); bytes != used || err != nil {
		t.Errorf("UsedCapacity = %d, %v, want %d, nil", bytes, err, used)
	}
}

func TestMicroVMImageStorageLookupOffline(t *testing.T) {
	type scenario struct {
		name, id, resources, snapshot string
		max, used                     uint64
		maxDenied, usedDenied, cancel bool
	}
	for _, tt := range []scenario{
		{name: "missing baseline and snapshot", id: testOwnedImage, resources: "[]", snapshot: "null"},
		{name: "missing one size", id: testOwnedImage, resources: `[{"minimumMemoryInMiB":1024}]`, max: 16 << 30, snapshot: `{"diskSnapshotSizeInBytes":10}`},
		{name: "missing build details", id: testOwnedImage, resources: `[{"minimumMemoryInMiB":2048}]`, max: 32 << 30, usedDenied: true},
		{name: "missing version details", id: testOwnedImage, snapshot: `{"diskSnapshotSizeInBytes":10,"memorySnapshotSizeInBytes":20}`, used: 30, maxDenied: true},
		{name: "cancel build read", id: testOwnedImage, resources: `[{"minimumMemoryInMiB":4096}]`, max: 64 << 30, cancel: true},
		{name: "third-party storage", id: testSharedImage, resources: `[{"minimumMemoryInMiB":8192}]`, max: 128 << 30},
		{name: "provider storage", id: testManagedImage, resources: `[{"minimumMemoryInMiB":9000}]`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			localLambda(t, func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				path := testImagesPath + "/" + tt.id
				switch {
				case req.Method == http.MethodPost && req.ParseForm() == nil && req.Form.Get("Action") == "GetCallerIdentity":
					w.Header().Set("Content-Type", "text/xml")
					io.WriteString(w, `<GetCallerIdentityResponse><GetCallerIdentityResult><Arn>arn:aws:iam::000000000000:user/test</Arn><Account>000000000000</Account></GetCallerIdentityResult></GetCallerIdentityResponse>`)
				case req.URL.Path == path:
					fmt.Fprintf(w, `{"imageArn":%q,"latestActiveImageVersion":"7"}`, tt.id)
				case req.URL.Path == path+"/versions/7":
					if tt.maxDenied {
						imageAPIError(w, http.StatusForbidden, "AccessDeniedException")
						return
					}
					fmt.Fprintf(w, `{"imageArn":%q,"imageVersion":"7","resources":%s}`, tt.id, tt.resources)
				case req.URL.Path == path+"/versions" && tt.id == testOwnedImage:
					io.WriteString(w, `{"items":[{"imageVersion":"7"}]}`)
				case req.URL.Path == path+"/versions/7/builds" && tt.id == testOwnedImage:
					io.WriteString(w, `{"items":[{"buildId":"a"}]}`)
				case req.URL.Path == path+"/versions/7/builds/a" && tt.id == testOwnedImage:
					switch {
					case tt.cancel:
						cancel()
						<-req.Context().Done()
					case tt.usedDenied:
						imageAPIError(w, http.StatusForbidden, "AccessDeniedException")
					default:
						writeStorageBuild(w, tt.id, "7", "a", tt.snapshot)
					}
				default:
					t.Errorf("unexpected storage request %s %s", req.Method, req.URL)
					w.WriteHeader(http.StatusBadRequest)
				}
			})
			image, err := New().LookupImage(ctx, testRegion, spotsh.ImageID(tt.id))
			if err != nil || image == nil {
				t.Fatalf("LookupImage = %v, %v", image, err)
			}
			max, maxErr := image.MaxCapacity()
			if max != tt.max || (tt.maxDenied && !apiErrorIs(maxErr, "AccessDeniedException")) ||
				(!tt.maxDenied && maxErr != nil) {
				t.Errorf("MaxCapacity = %d, %v, want %d, denied %t", max, maxErr, tt.max, tt.maxDenied)
			}
			used, usedErr := image.UsedCapacity()
			if used != tt.used || (tt.usedDenied && !apiErrorIs(usedErr, "AccessDeniedException")) ||
				(tt.cancel && !errors.Is(usedErr, context.Canceled)) ||
				(!tt.usedDenied && !tt.cancel && usedErr != nil) {
				t.Errorf("UsedCapacity = %d, %v, want %d, denied %t, canceled %t", used, usedErr, tt.used, tt.usedDenied, tt.cancel)
			}
		})
	}
}
