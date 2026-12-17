/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mikeb26/spotsh/provider"
)

const (
	testBuildImage  = "arn:aws:lambda:us-west-2:000000000000:microvm-image:custom"
	testBuildRole   = "arn:aws:iam::000000000000:role/custom"
	testBuildBucket = "existing-build-bucket"
)

func localEditor(t *testing.T, account func() string) {
	t.Helper()
	localLambda(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodGet {
			managedImagesResponse(w, managedImagesRegion(t, req))
			return
		}
		if err := req.ParseForm(); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch req.Form.Get("Action") {
		case "DescribeRegions":
			describeRegionsResponse(t, w, req)
		case "GetCallerIdentity":
			id := account()
			w.Header().Set("Content-Type", "text/xml")
			fmt.Fprintf(w, `<GetCallerIdentityResponse><GetCallerIdentityResult><Arn>arn:aws:iam::%s:user/test</Arn><Account>%s</Account></GetCallerIdentityResult></GetCallerIdentityResponse>`, id, id)
		default:
			t.Errorf("unexpected editor API action %q", req.Form.Get("Action"))
			w.WriteHeader(http.StatusBadRequest)
		}
	})
}

func loadEditorSettings(t *testing.T) settings {
	t.Helper()
	file, err := New().settingsFile()
	if err != nil {
		t.Fatal(err)
	}
	saved, err := file.Load()
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

func TestMicroVMConfigureOffline(t *testing.T) {
	var other atomic.Bool
	localEditor(t, func() string {
		if other.Load() {
			return "000000000001"
		}
		return "000000000000"
	})
	ctx := context.Background()
	p := New()
	var out bytes.Buffer
	input := bufio.NewReader(strings.NewReader(strings.Join([]string{
		testRegion, testBuildImage, testBuildBucket, testBuildRole, "next editor",
	}, "\n")))
	if err := p.Configure(ctx, testWest, input, &out); err != nil {
		t.Fatal(err)
	}
	recipe, err := defaultRecipe()
	if err != nil {
		t.Fatal(err)
	}
	location := buildLocation{"aws", "000000000000", testWest}
	if !strings.Contains(out.String(), "["+location.imageARN(recipe.name)+"] (spotsh-managed)") {
		t.Error("missing managed image default")
	}
	if next, err := input.ReadString('\n'); next != "next editor" || err != io.EOF {
		t.Fatalf("next input = %q, %v", next, err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestMicroVMSettingsReloadProcess$")
	cmd.Env = append(os.Environ(), "SPOTSH_TEST_RELOAD_MICROVM_SETTINGS=1")
	if result, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("reload settings in new process: %v\n%s", err, result)
	}

	out.Reset()
	if err := p.Configure(ctx, testWest, strings.NewReader("\n\n\n\n"), &out); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{testBuildImage, testBuildBucket, testBuildRole} {
		if !strings.Contains(out.String(), "["+value+"] (existing") {
			t.Errorf("missing effective saved value %s", value)
		}
	}

	other.Store(true)
	out.Reset()
	if err := p.Configure(ctx, testWest, strings.NewReader("\n\n\n\n"), &out); err != nil {
		t.Fatal(err)
	}
	location.account = "000000000001"
	defaults, err := location.resources(buildResources{})
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{defaults.Bucket, defaults.RoleARN} {
		if !strings.Contains(out.String(), "["+value+"] (spotsh-managed)") {
			t.Errorf("missing effective managed value %s", value)
		}
	}
	for _, value := range []string{testBuildBucket, testBuildRole} {
		if strings.Contains(out.String(), value) {
			t.Errorf("other account's build choice appeared in prompts: %s", value)
		}
	}
	if got := loadEditorSettings(t).Builds[location.accountKey()][testWest]; got != defaults {
		t.Fatalf("other account's saved defaults = %+v, want %+v", got, defaults)
	}

	other.Store(false)
	out.Reset()
	if err := p.Configure(ctx, testWest, strings.NewReader("-\n-\n-\n-\n"), &out); err != nil {
		t.Fatal(err)
	}
	saved := loadEditorSettings(t)
	location.account = "000000000000"
	defaults, err = location.resources(buildResources{})
	if err != nil {
		t.Fatal(err)
	}
	if got := saved.Builds[location.accountKey()][testWest]; got != defaults {
		t.Fatalf("restored build defaults = %+v, want %+v", got, defaults)
	}
	if saved.DefaultRegion != "" || len(saved.Images) != 0 {
		t.Fatalf("cleared choices still saved: %+v", saved)
	}
	if len(saved.Builds) != 2 {
		t.Fatalf("saved build accounts = %d, want 2", len(saved.Builds))
	}
}

func TestMicroVMSettingsReloadProcess(t *testing.T) {
	if os.Getenv("SPOTSH_TEST_RELOAD_MICROVM_SETTINGS") != "1" {
		return
	}
	saved := loadEditorSettings(t)
	want := buildResources{Bucket: testBuildBucket, RoleARN: testBuildRole}
	if saved.DefaultRegion != testRegion || saved.Images[testWest] != testBuildImage ||
		saved.Builds["aws/000000000000"][testWest] != want {
		t.Fatalf("unexpected persisted settings %+v", saved)
	}
}

type editorBarrier struct {
	reached chan<- struct{}
	release <-chan struct{}
}

func (w editorBarrier) Write(p []byte) (int, error) {
	if bytes.HasPrefix(p, []byte("IAM build role ARN")) {
		w.reached <- struct{}{}
		<-w.release
	}
	return len(p), nil
}

func TestMicroVMConfigureConcurrentRegionsOffline(t *testing.T) {
	localEditor(t, func() string { return "000000000000" })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	reached := make(chan struct{}, 2)
	release := make(chan struct{})
	finished := make(chan error, 2)
	p := New()
	for _, region := range []provider.RegionID{testRegion, testWest} {
		go func() {
			input := "\n\ncustom-bucket-" + string(region) + "\n\n"
			finished <- p.Configure(ctx, region, strings.NewReader(input), editorBarrier{reached, release})
		}()
	}
	for range 2 {
		select {
		case <-reached:
		case err := <-finished:
			close(release)
			t.Fatalf("editor finished before both reached the last prompt: %v", err)
		case <-ctx.Done():
			close(release)
			t.Fatal(ctx.Err())
		}
	}
	close(release)
	for range 2 {
		if err := <-finished; err != nil {
			t.Fatal(err)
		}
	}
	saved := loadEditorSettings(t)
	for _, region := range []provider.RegionID{testRegion, testWest} {
		got := saved.Builds["aws/000000000000"][region]
		if want := "custom-bucket-" + string(region); got.Bucket != want || got.ManageBucket || !got.ManageRole {
			t.Errorf("build for %s = %+v, want existing bucket %s and managed role", region, got, want)
		}
	}
}

type cancelEditor struct {
	context.CancelFunc
}

func (w cancelEditor) Write(p []byte) (int, error) {
	if bytes.HasPrefix(p, []byte("IAM build role ARN")) {
		w.CancelFunc()
	}
	return len(p), nil
}

func TestMicroVMConfigureAbortOffline(t *testing.T) {
	localEditor(t, func() string { return "000000000000" })
	file, err := New().settingsFile()
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Save(settings{DefaultRegion: testRegion}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(file.Path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := New()
	if err := p.Configure(ctx, testWest, strings.NewReader(testWest+"\n\nother-bucket\n\n"), cancelEditor{cancel}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Configure = %v", err)
	}
	if err := p.Configure(context.Background(), testWest, strings.NewReader(testWest+"\n"), io.Discard); !errors.Is(err, io.EOF) {
		t.Fatalf("truncated Configure = %v", err)
	}
	after, err := os.ReadFile(file.Path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("aborted editor changed settings: %v", err)
	}
}

func TestMicroVMConfigureValidationOffline(t *testing.T) {
	localEditor(t, func() string { return "000000000000" })
	type scenario struct {
		name, input, want string
	}
	cases := []scenario{
		{"disabled default", "ap-east-1\n", "is not enabled"},
		{"unsupported default", testEmpty + "\n", "are unavailable"},
		{"out-of-region image", "\narn:aws:lambda:us-east-1:000000000000:microvm-image:custom\n", "SSH-ready MicroVM image ARN"},
		{"invalid bucket", "\n\ns3://bad-bucket\n\n", errInvalidBucket.Error()},
		{"out-of-account role", "\n\n\narn:aws:iam::000000000001:role/custom\n", errInvalidBuildRole.Error()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := New()
			err := p.Configure(context.Background(), testWest, strings.NewReader(tc.input), io.Discard)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Configure = %v, want %q", err, tc.want)
			}
			if _, err := os.Stat(os.Getenv("XDG_CONFIG_HOME")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("failed editor wrote settings: %v", err)
			}
		})
	}
}
