/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package ec2

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/smithy-go"
	"github.com/mikeb26/spotsh"
)

func regionalImageTestConfig(t *testing.T, handler http.HandlerFunc) aws.Config {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(home, "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(home, "credentials"))
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	const region = "us-west-2"
	const key = "image-test-key"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse AWS request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		auth := r.Header.Get("Authorization")
		if !strings.Contains(auth, "Credential="+key+"/") || !strings.Contains(auth, "/"+region+"/ec2/") {
			t.Error("expected fake credentials signed for the fixture's EC2 region")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/xml")
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	return aws.Config{
		Region:           region,
		Credentials:      credentials.NewStaticCredentialsProvider(key, "image-test-secret", ""),
		HTTPClient:       server.Client(),
		BaseEndpoint:     aws.String(server.URL),
		RetryMaxAttempts: 1,
	}
}

func writeRegionalImageList(w http.ResponseWriter, images, token string) {
	fmt.Fprintf(w, `<DescribeImagesResponse><imagesSet>%s</imagesSet><nextToken>%s</nextToken></DescribeImagesResponse>`, images, token)
}

func writeRegionalImageError(w http.ResponseWriter) {
	w.WriteHeader(http.StatusForbidden)
	fmt.Fprint(w, `<Response><Errors><Error><Code>UnauthorizedOperation</Code><Message>operation denied</Message></Error></Errors></Response>`)
}

func isRegionalImageDenied(err error) bool {
	var apiErr smithy.APIError
	return errors.As(err, &apiErr) && apiErr.ErrorCode() == "UnauthorizedOperation"
}

func TestRegionalImageInventoryOffline(t *testing.T) {
	for _, test := range []struct {
		name string
		fail bool
	}{
		{name: "second page"},
		{name: "later page failure", fail: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := regionalImageTestConfig(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Form.Get("Action") != "DescribeImages" || r.Form.Get("Owner.1") != "self" || r.Form.Get("Owner.2") != "" || r.Form.Get("ImageId.1") != "" || r.Form.Get("MaxResults") == "" {
					t.Errorf("expected a paginated self inventory request, got %v", r.Form)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				switch r.Form.Get("NextToken") {
				case "":
					writeRegionalImageList(w, `<item><imageId>ami-first</imageId><name>first</name><imageState>available</imageState></item>`, "page-two")
				case "page-two":
					if test.fail {
						writeRegionalImageError(w)
						return
					}
					writeRegionalImageList(w, `<item><imageId>ami-second</imageId></item>`, "")
				default:
					t.Errorf("unexpected token %q", r.Form.Get("NextToken"))
					w.WriteHeader(http.StatusBadRequest)
				}
			})
			images, err := ListImages(context.Background(), cfg)
			legacy, legacyErr := LookupImages(cfg)
			if test.fail {
				if images != nil || !isRegionalImageDenied(err) || len(legacy.Images) != 0 || !isRegionalImageDenied(legacyErr) {
					t.Fatalf("incomplete list returned %v, %v and legacy list %v, %v", images, err, legacy, legacyErr)
				}
				return
			}
			if err != nil || len(images) != 2 || images[0].ID() != "ami-first" || images[1].ID() != "ami-second" {
				t.Fatalf("ListImages() = %v, %v, want both pages", images, err)
			}
			if images[1].Owner() != spotsh.ImageOwnerSelf {
				t.Errorf("inventory owner = %q, want self", images[1].Owner())
			}
			if name, err := images[1].Name(); name != "" || err != nil {
				t.Errorf("omitted name = %q, %v", name, err)
			}
			if state, err := images[1].State(); state != spotsh.ImageStateUnknown || err != nil {
				t.Errorf("omitted state = %q, %v", state, err)
			}
			if legacyErr != nil || len(legacy.Images) != 2 || legacy.Images["ami-second"].Ownership != "self" {
				t.Fatalf("legacy inventory = %v, %v, want both pages", legacy, legacyErr)
			}
		})
	}
}

func TestRegionalImageLookupOffline(t *testing.T) {
	const owned = `<item><imageId>ami-owned</imageId><imageOwnerId>000000000001</imageOwnerId><imageState>pending</imageState></item>`
	cfg := regionalImageTestConfig(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Form.Get("Action") != "DescribeImages" {
			t.Errorf("unexpected action %q", r.Form.Get("Action"))
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Form.Get("Owner.1") == "self" {
			switch r.Form.Get("Filter.1.Value.1") {
			case "", "ami-owned":
				writeRegionalImageList(w, owned, "")
			case "ami-shared":
				writeRegionalImageList(w, "", "")
			default:
				t.Errorf("unexpected ownership query %v", r.Form)
				w.WriteHeader(http.StatusBadRequest)
			}
			return
		}
		if r.Form.Get("Owner.1") != "" || r.Form.Get("ExecutableBy.1") != "" || r.Form.Get("ImageId.2") != "" {
			t.Errorf("expected an unrestricted exact-ID request, got %v", r.Form)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch r.Form.Get("ImageId.1") {
		case "ami-owned":
			writeRegionalImageList(w, owned, "")
		case "ami-shared":
			writeRegionalImageList(w, `<item><imageId>ami-shared</imageId><imageOwnerId>000000000002</imageOwnerId><name>shared</name><imageState>available</imageState></item>`, "")
		case "ami-public":
			writeRegionalImageList(w, `<item><imageId>ami-public</imageId><imageOwnerAlias>amazon</imageOwnerAlias><isPublic>true</isPublic><imageState>available</imageState></item>`, "")
		case "ami-unknown":
			writeRegionalImageList(w, `<item><imageId>ami-unknown</imageId><imageState>future-state</imageState></item>`, "")
		case "ami-mismatch":
			writeRegionalImageList(w, owned, "")
		case "ami-missing":
			writeRegionalImageList(w, "", "")
		default:
			t.Errorf("missing or unexpected AMI ID in %v", r.Form)
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	ctx := context.Background()
	images, err := ListImages(ctx, cfg)
	if err != nil || len(images) != 1 || images[0].ID() != "ami-owned" {
		t.Fatalf("inventory = %v, %v, want only ami-owned", images, err)
	}
	for _, test := range []struct {
		id    spotsh.ImageID
		owner spotsh.ImageOwner
		name  string
		state spotsh.ImageState
	}{
		{id: "ami-owned", owner: spotsh.ImageOwnerSelf, state: spotsh.ImageStateCreating},
		{id: "ami-shared", owner: spotsh.ImageOwnerThirdParty, name: "shared", state: spotsh.ImageStateReady},
		{id: "ami-public", owner: spotsh.ImageOwnerProvider, state: spotsh.ImageStateReady},
		{id: "ami-unknown", owner: spotsh.ImageOwnerUnknown, state: spotsh.ImageStateUnknown},
	} {
		image, err := LookupImage(ctx, cfg, test.id)
		if err != nil {
			t.Fatalf("LookupImage(%q): %v", test.id, err)
		}
		if image.ID() != test.id || image.Owner() != test.owner {
			t.Errorf("LookupImage(%q) ID = %q, owner = %q", test.id, image.ID(), image.Owner())
		}
		if name, err := image.Name(); name != test.name || err != nil {
			t.Errorf("LookupImage(%q) name = %q, %v, want %q", test.id, name, err, test.name)
		}
		if state, err := image.State(); state != test.state || err != nil {
			t.Errorf("LookupImage(%q) state = %q, %v, want %q", test.id, state, err, test.state)
		}
		if test.owner != spotsh.ImageOwnerSelf {
			if err := image.Destroy(ctx); !errors.Is(err, errors.ErrUnsupported) {
				t.Errorf("Destroy(%q) error = %v, want unsupported", test.id, err)
			}
		}
	}
	for _, id := range []spotsh.ImageID{"", "ami-missing", "ami-mismatch"} {
		if image, err := LookupImage(ctx, cfg, id); image != nil || err == nil {
			t.Errorf("LookupImage(%q) = %v, %v, want error", id, image, err)
		}
	}
}

func TestRegionalImageDestroyOffline(t *testing.T) {
	const backing = `<blockDeviceMapping><item><ebs><snapshotId>snap-shared</snapshotId></ebs></item></blockDeviceMapping>`
	const target = `<item><imageId>ami-target</imageId>` + backing + `</item>`
	const other = `<item><imageId>ami-other</imageId>` + backing + `</item>`
	cfg := regionalImageTestConfig(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Form.Get("Action") {
		case "DescribeImages":
			if r.Form.Get("Owner.1") != "self" {
				t.Errorf("expected self inventory, got %v", r.Form)
			}
			writeRegionalImageList(w, target+other, "")
		case "DescribeSnapshots":
			writeRegionalSnapshotList(w, "", "")
		case "DeregisterImage":
			if r.Form.Get("DeleteAssociatedSnapshots") != "false" {
				t.Errorf("deregistration must preserve snap-shared, got %v", r.Form)
			}
			switch r.Form.Get("ImageId") {
			case "ami-target":
				fmt.Fprint(w, `<DeregisterImageResponse><return>true</return></DeregisterImageResponse>`)
			case "ami-other":
				writeRegionalImageError(w)
			default:
				t.Errorf("unexpected deregistration request %v", r.Form)
				w.WriteHeader(http.StatusBadRequest)
			}
		default:
			t.Errorf("unexpected AWS action %q", r.Form.Get("Action"))
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	ctx := context.Background()
	images, err := ListImages(ctx, cfg)
	if err != nil || len(images) != 2 || images[0].ID() != "ami-target" || images[1].ID() != "ami-other" {
		t.Fatalf("ListImages() = %v, %v, want both AMIs sharing snap-shared", images, err)
	}
	if err := images[0].Destroy(ctx); err != nil {
		t.Fatalf("Destroy(ami-target): %v", err)
	}
	if err := images[1].Destroy(ctx); !isRegionalImageDenied(err) {
		t.Errorf("Destroy(ami-other) error = %v, want UnauthorizedOperation", err)
	}
}

func writeRegionalSnapshotList(w http.ResponseWriter, snapshots, token string) {
	fmt.Fprintf(w, `<DescribeSnapshotsResponse><snapshotSet>%s</snapshotSet><nextToken>%s</nextToken></DescribeSnapshotsResponse>`, snapshots, token)
}

func TestRegionalImageCapacityOffline(t *testing.T) {
	const capacityImage = `<item><imageId>ami-capacity</imageId><name>capacity</name><blockDeviceMapping>
		<item><ebs><volumeSize>8</volumeSize><snapshotId>snap-owned</snapshotId></ebs></item>
		<item><ebs><volumeSize>2</volumeSize><snapshotId>snap-owned</snapshotId></ebs></item>
		<item><ebs><volumeSize>4</volumeSize><snapshotId>snap-foreign</snapshotId></ebs></item>
		<item><ebs><volumeSize>1</volumeSize><snapshotId>snap-second</snapshotId></ebs></item>
		<item><virtualName>ephemeral0</virtualName></item>
	</blockDeviceMapping></item>`
	const sharedBacking = `<item><imageId>ami-shared-backing</imageId><blockDeviceMapping>
		<item><ebs><snapshotId>snap-owned</snapshotId></ebs></item>
	</blockDeviceMapping></item>`
	const omittedData = `<item><imageId>ami-omitted</imageId><blockDeviceMapping>
		<item><ebs><snapshotId>snap-omitted</snapshotId></ebs></item><item><ebs/></item>
	</blockDeviceMapping></item>`
	const snapshot = `<item><snapshotId>snap-owned</snapshotId><fullSnapshotSizeInBytes>629145600</fullSnapshotSizeInBytes></item>`
	const secondSnapshot = `<item><snapshotId>snap-second</snapshotId><fullSnapshotSizeInBytes>1048576</fullSnapshotSizeInBytes></item>`
	const unknownSize = `<item><snapshotId>snap-omitted</snapshotId><volumeSize>8</volumeSize></item>`

	for _, test := range []struct {
		name            string
		failSecondPage  bool
		wantUsedBytes   uint64
		wantSharedBytes uint64
	}{
		{name: "capacities", wantUsedBytes: 601 << 20, wantSharedBytes: 600 << 20},
		{name: "later snapshot page failure", failSecondPage: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var snapshotCalls atomic.Int32
			cfg := regionalImageTestConfig(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Form.Get("Action") {
				case "DescribeImages":
					writeRegionalImageList(w, capacityImage+sharedBacking+omittedData, "")
				case "DescribeSnapshots":
					snapshotCalls.Add(1)
					if r.Form.Get("Owner.1") != "self" || r.Form.Get("Owner.2") != "" || r.Form.Get("SnapshotId.1") != "" ||
						r.Form.Get("Filter.1.Name") != "snapshot-id" || r.Form.Get("MaxResults") == "" {
						t.Errorf("expected a paginated account-owned snapshot filter, got %v", r.Form)
					}
					for i, id := range []string{"snap-foreign", "snap-omitted", "snap-owned", "snap-second", ""} {
						if got := r.Form.Get(fmt.Sprintf("Filter.1.Value.%d", i+1)); got != id {
							t.Errorf("snapshot filter value %d = %q, want %q", i+1, got, id)
						}
					}
					switch r.Form.Get("NextToken") {
					case "":
						writeRegionalSnapshotList(w, snapshot+unknownSize, "more-snapshots")
					case "more-snapshots":
						if test.failSecondPage {
							writeRegionalImageError(w)
							return
						}
						writeRegionalSnapshotList(w, secondSnapshot, "")
					default:
						t.Errorf("unexpected snapshot request %v", r.Form)
						w.WriteHeader(http.StatusBadRequest)
					}
				default:
					t.Errorf("unexpected AWS action %q", r.Form.Get("Action"))
					w.WriteHeader(http.StatusBadRequest)
				}
			})

			images, err := ListImages(context.Background(), cfg)
			if err != nil || len(images) != 3 {
				t.Fatalf("ListImages() = %v, %v, want all AMIs", images, err)
			}
			for i, want := range []struct{ max, used uint64 }{
				{15 << 30, test.wantUsedBytes}, {0, test.wantSharedBytes}, {0, 0},
			} {
				if max, err := images[i].MaxCapacity(); max != want.max || err != nil {
					t.Errorf("MaxCapacity(%q) = %d, %v, want %d, nil", images[i].ID(), max, err, want.max)
				}
				used, err := images[i].UsedCapacity()
				if test.failSecondPage {
					if used != 0 || !isRegionalImageDenied(err) || !strings.Contains(err.Error(), string(images[i].ID())) {
						t.Errorf("UsedCapacity(%q) = %d, %v, want 0 and the snapshot page error", images[i].ID(), used, err)
					}
				} else if used != want.used || err != nil {
					t.Errorf("UsedCapacity(%q) = %d, %v, want %d, nil", images[i].ID(), used, err, want.used)
				}
			}

			legacy, err := LookupImages(cfg)
			if err != nil || len(legacy.Images) != 3 {
				t.Fatalf("legacy LookupImages() = %v, %v, want all AMIs", legacy, err)
			}
			if id, err := GetAmiIdFromName(cfg, ec2.NewFromConfig(cfg), "capacity"); id != "ami-capacity" || err != nil {
				t.Errorf("GetAmiIdFromName() = %q, %v, want ami-capacity", id, err)
			}
			if calls := snapshotCalls.Load(); calls != 2 {
				t.Errorf("DescribeSnapshots called %d times, want one batched request with two pages", calls)
			}
		})
	}
}

func TestRegionalImageCapacityCancellationOffline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cfg := regionalImageTestConfig(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Form.Get("Action") {
		case "DescribeImages":
			writeRegionalImageList(w, `<item><imageId>ami-cancel</imageId><blockDeviceMapping><item><ebs><volumeSize>8</volumeSize><snapshotId>snap-cancel</snapshotId></ebs></item></blockDeviceMapping></item>`, "")
		case "DescribeSnapshots":
			cancel()
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
				t.Error("the canceled operation context did not reach DescribeSnapshots")
			}
		default:
			t.Errorf("unexpected AWS action %q", r.Form.Get("Action"))
			w.WriteHeader(http.StatusBadRequest)
		}
	})

	image, err := LookupImage(ctx, cfg, "ami-cancel")
	if err != nil || image == nil {
		t.Fatalf("LookupImage() = %v, %v, want the described AMI", image, err)
	}
	if max, err := image.MaxCapacity(); max != 8<<30 || err != nil {
		t.Errorf("MaxCapacity() = %d, %v, want 8 GiB, nil", max, err)
	}
	if used, err := image.UsedCapacity(); used != 0 || !errors.Is(err, context.Canceled) {
		t.Errorf("UsedCapacity() = %d, %v, want 0, context.Canceled", used, err)
	}
}
