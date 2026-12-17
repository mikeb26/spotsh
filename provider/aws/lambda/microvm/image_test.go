/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync/atomic"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/lambdamicrovms"
	"github.com/mikeb26/spotsh"
)

const (
	testOwnedImage   = "arn:aws:lambda:us-east-1:000000000000:microvm-image:mine"
	testSharedImage  = "arn:aws:lambda:us-east-1:000000000001:microvm-image:shared"
	testManagedImage = "arn:aws:lambda:us-east-1:aws:microvm-image:managed"
	testImagesPath   = apiPath + "/microvm-images"
)

func imageAPIError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("X-Amzn-Errortype", code)
	w.WriteHeader(status)
	fmt.Fprintf(w, `{"message":%q}`, code)
}

func TestMicroVMImageInventoryOffline(t *testing.T) {
	for _, scenario := range []string{"complete", "page failure", "duplicate token"} {
		t.Run(scenario, func(t *testing.T) {
			var pages atomic.Int32
			localLambda(t, func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if req.Method != http.MethodGet || req.URL.Path != testImagesPath {
					t.Errorf("unexpected inventory request %s %s", req.Method, req.URL)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				switch pages.Add(1) {
				case 1:
					if token := req.URL.Query().Get("nextToken"); token != "" {
						t.Errorf("unexpected first-page token %q", token)
					}
					fmt.Fprintf(w, `{"items":[{"imageArn":%q,"name":"mine","state":"CREATED","latestActiveImageVersion":"7"}],"nextToken":"page2"}`, testOwnedImage)
				case 2:
					if token := req.URL.Query().Get("nextToken"); token != "page2" {
						t.Errorf("unexpected second-page token %q", token)
					}
					switch scenario {
					case "page failure":
						imageAPIError(w, http.StatusForbidden, "AccessDeniedException")
					case "duplicate token":
						io.WriteString(w, `{"items":[],"nextToken":"page2"}`)
					default:
						fmt.Fprintf(w, `{"items":[{"imageArn":%q,"state":"UPDATING"}]}`, testOwnedImage+"-next")
					}
				default:
					t.Errorf("unexpected inventory page")
					w.WriteHeader(http.StatusBadRequest)
				}
			})
			cfg, err := regionalConfig(t.Context(), testRegion)
			if err != nil {
				t.Fatal(err)
			}
			images, err := listImages(t.Context(), cfg)
			switch scenario {
			case "complete":
				if err != nil || len(images) != 2 {
					t.Fatalf("listImages = %v, %v", images, err)
				}
				assertMicroVMImage(t, images[0], testOwnedImage, spotsh.ImageOwnerSelf, "mine", spotsh.ImageStateReady)
				if images[0].activeVersion != "7" {
					t.Errorf("active version = %q, want 7", images[0].activeVersion)
				}
				assertMicroVMImage(t, images[1], testOwnedImage+"-next", spotsh.ImageOwnerSelf, "", spotsh.ImageStateCreating)
			case "page failure":
				if images != nil || !apiErrorIs(err, "AccessDeniedException") {
					t.Fatalf("listImages = %v, %v, want only service error", images, err)
				}
			case "duplicate token":
				if images != nil || !errors.Is(err, errRepeatedImageToken) {
					t.Fatalf("listImages = %v, %v, want only pagination error", images, err)
				}
			}
			if pages.Load() != 2 {
				t.Fatalf("inventory fetched %d pages, want 2", pages.Load())
			}
		})
	}
}

func assertMicroVMImage(t *testing.T, image *Image, id spotsh.ImageID, owner spotsh.ImageOwner, name string, state spotsh.ImageState) {
	t.Helper()
	if image.ID() != id || image.Owner() != owner {
		t.Errorf("image identity = (%q, %q), want (%q, %q)", image.ID(), image.Owner(), id, owner)
	}
	if value, err := image.Name(); value != name || err != nil {
		t.Errorf("image name = %q, %v, want %q", value, err, name)
	}
	if value, err := image.State(); value != state || err != nil {
		t.Errorf("image state = %q, %v, want %q", value, err, state)
	}
}

func TestMicroVMImageLookupOffline(t *testing.T) {
	type scenario struct {
		name    string
		id      spotsh.ImageID
		owner   spotsh.ImageOwner
		want    error
		missing bool
	}
	for _, tt := range []scenario{
		{name: "owned", id: testOwnedImage, owner: spotsh.ImageOwnerSelf},
		{name: "shared", id: testSharedImage, owner: spotsh.ImageOwnerThirdParty},
		{name: "provider", id: testManagedImage, owner: spotsh.ImageOwnerProvider},
		{name: "missing", id: testSharedImage, missing: true},
		{name: "wrong region", id: testBuildImage, want: errInvalidImageARN},
		{name: "mismatched response", id: testOwnedImage, want: errMismatchedImageARN},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var gets, identity atomic.Int32
			localLambda(t, func(w http.ResponseWriter, req *http.Request) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == testImagesPath+"/"+string(tt.id):
					gets.Add(1)
					w.Header().Set("Content-Type", "application/json")
					if tt.missing {
						imageAPIError(w, http.StatusNotFound, "ResourceNotFoundException")
						return
					}
					returned := tt.id
					if tt.want == errMismatchedImageARN {
						returned = testSharedImage
					}
					fmt.Fprintf(w, `{"imageArn":%q,"name":"guest","state":"CREATED"}`, returned)
				case req.Method == http.MethodPost && req.ParseForm() == nil && req.Form.Get("Action") == "GetCallerIdentity":
					identity.Add(1)
					w.Header().Set("Content-Type", "text/xml")
					io.WriteString(w, `<GetCallerIdentityResponse><GetCallerIdentityResult><Arn>arn:aws:iam::000000000000:user/test</Arn><Account>000000000000</Account></GetCallerIdentityResult></GetCallerIdentityResponse>`)
				default:
					t.Errorf("unexpected lookup request %s %s", req.Method, req.URL)
					w.WriteHeader(http.StatusBadRequest)
				}
			})
			cfg, err := regionalConfig(t.Context(), testRegion)
			if err != nil {
				t.Fatal(err)
			}
			image, err := lookupImage(t.Context(), cfg, tt.id)
			switch {
			case tt.missing:
				if image != nil || !apiErrorIs(err, "ResourceNotFoundException") {
					t.Fatalf("lookupImage = %v, %v, want only not-found error", image, err)
				}
			case tt.want != nil:
				if image != nil || !errors.Is(err, tt.want) {
					t.Fatalf("lookupImage = %v, %v, want only %v", image, err, tt.want)
				}
			default:
				if err != nil || image == nil {
					t.Fatalf("lookupImage = %v, %v", image, err)
				}
				assertMicroVMImage(t, image, tt.id, tt.owner, "guest", spotsh.ImageStateReady)
				if tt.owner != spotsh.ImageOwnerSelf && !errors.Is(image.Destroy(t.Context()), errors.ErrUnsupported) {
					t.Error("Destroy should reject images owned by another account")
				}
			}
			wantGets, wantIdentity := int32(1), int32(0)
			if tt.want == errInvalidImageARN {
				wantGets = 0
			}
			if tt.owner == spotsh.ImageOwnerSelf || tt.owner == spotsh.ImageOwnerThirdParty {
				wantIdentity = 1
			}
			if gets.Load() != wantGets || identity.Load() != wantIdentity {
				t.Errorf("get and identity calls = %d, %d, want %d, %d", gets.Load(), identity.Load(), wantGets, wantIdentity)
			}
			if _, err := os.Stat(os.Getenv("XDG_CONFIG_HOME")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("lookup wrote settings: %v", err)
			}
		})
	}
}

func TestMicroVMImageLaunchabilityOffline(t *testing.T) {
	type scenario struct {
		name, imageState, version, state, status string
		want                                     error
	}
	for _, tt := range []scenario{
		{name: "updating image", imageState: "UPDATING", version: "7", state: "SUCCESSFUL", status: "ACTIVE", want: errImageUnavailable},
		{name: "active", version: "7", state: "SUCCESSFUL", status: "ACTIVE"},
		{name: "no active version", want: errNoActiveImageVersion},
		{name: "inactive", version: "7", state: "SUCCESSFUL", status: "INACTIVE", want: errImageUnavailable},
		{name: "unavailable", version: "7", state: "IN_PROGRESS", status: "ACTIVE", want: errImageUnavailable},
		{name: "version mismatch", version: "8", state: "SUCCESSFUL", status: "ACTIVE", want: errMismatchedImageVersion},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var versions atomic.Int32
			localLambda(t, func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				path := testImagesPath + "/" + testSharedImage
				switch {
				case req.Method == http.MethodGet && req.URL.Path == path:
					active := "7"
					if tt.version == "" {
						active = ""
					}
					fmt.Fprintf(w, `{"imageArn":%q,"state":%q,"latestActiveImageVersion":%q}`, testSharedImage, cmp.Or(tt.imageState, "CREATED"), active)
				case req.Method == http.MethodGet && req.URL.Path == path+"/versions/7":
					versions.Add(1)
					fmt.Fprintf(w, `{"imageArn":%q,"imageVersion":%q,"state":%q,"status":%q}`, testSharedImage, tt.version, tt.state, tt.status)
				default:
					t.Errorf("unexpected launch check request %s %s", req.Method, req.URL)
					w.WriteHeader(http.StatusBadRequest)
				}
			})
			cfg, err := regionalConfig(t.Context(), testRegion)
			if err != nil {
				t.Fatal(err)
			}
			image, err := checkLaunchImage(t.Context(), lambdamicrovms.NewFromConfig(cfg), testRegion, testSharedImage)
			if !errors.Is(err, tt.want) || (tt.want == nil && image.String() != testSharedImage) {
				t.Errorf("checkLaunchImage = %v, %v, want error %v", image, err, tt.want)
			}
			if got := versions.Load(); (got == 1) != (tt.version != "" && tt.imageState != "UPDATING") {
				t.Errorf("unexpected version request count %d", got)
			}
		})
	}
}

func TestMicroVMImageDestroyOffline(t *testing.T) {
	for _, denied := range []bool{false, true} {
		name := "success"
		if denied {
			name = "denied"
		}
		t.Run(name, func(t *testing.T) {
			var deletes atomic.Int32
			localLambda(t, func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case req.Method == http.MethodGet && req.URL.Path == testImagesPath:
					fmt.Fprintf(w, `{"items":[{"imageArn":%q,"name":"mine","state":"CREATED"}]}`, testOwnedImage)
				case req.Method == http.MethodDelete && req.URL.Path == testImagesPath+"/"+testOwnedImage:
					deletes.Add(1)
					if denied {
						imageAPIError(w, http.StatusForbidden, "AccessDeniedException")
						return
					}
					fmt.Fprintf(w, `{"imageIdentifier":%q,"state":"DELETING"}`, testOwnedImage)
				default:
					t.Errorf("unexpected delete request %s %s", req.Method, req.URL)
					w.WriteHeader(http.StatusBadRequest)
				}
			})
			cfg, err := regionalConfig(t.Context(), testRegion)
			if err != nil {
				t.Fatal(err)
			}
			images, err := listImages(t.Context(), cfg)
			if err != nil || len(images) != 1 {
				t.Fatalf("listImages = %v, %v", images, err)
			}
			if err := images[0].Destroy(t.Context()); (denied && !apiErrorIs(err, "AccessDeniedException")) || (!denied && err != nil) {
				t.Fatalf("Destroy error = %v, denied = %v", err, denied)
			}
			if deletes.Load() != 1 {
				t.Errorf("DeleteMicrovmImage calls = %d, want 1", deletes.Load())
			}
		})
	}
}
