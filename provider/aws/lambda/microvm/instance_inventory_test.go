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
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/lambdamicrovms/types"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/provider"
)

const testMicrovmsPath = apiPath + "/microvms/"

func writeMicroVMDescription(w http.ResponseWriter, id string, state types.MicrovmState) {
	fmt.Fprintf(w, `{"microvmId":%q,"imageArn":%q,"state":%q}`, id, testOwnedImage, state)
}

func newInstanceRecord(t *testing.T, id spotsh.InstanceID) string {
	t.Helper()
	dir, err := instanceDir(testRegion, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestMicroVMInstanceInventoryOffline(t *testing.T) {
	var denyRead atomic.Bool
	var runningReads atomic.Int32
	handler := func(w http.ResponseWriter, r *http.Request) {
		id, ok := strings.CutPrefix(r.URL.Path, testMicrovmsPath)
		switch {
		case r.Method != http.MethodGet || !ok:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		case id == "mvm-active":
			runningReads.Add(1)
			writeMicroVMDescription(w, id, types.MicrovmStateRunning)
		case id == "mvm-expired":
			writeMicroVMDescription(w, id, types.MicrovmStateTerminated)
		case id == "mvm-missing" && denyRead.Load():
			imageAPIError(w, http.StatusForbidden, "AccessDeniedException")
		case id == "mvm-missing":
			imageAPIError(w, http.StatusNotFound, "ResourceNotFoundException")
		case id == "mvm-suspended":
			writeMicroVMDescription(w, id, types.MicrovmStateSuspended)
		case id == "mvm-terminating":
			writeMicroVMDescription(w, id, types.MicrovmStateTerminating)
		default:
			t.Errorf("unexpected instance lookup %q", id)
			w.WriteHeader(http.StatusBadRequest)
		}
	}
	localLambda(t, handler)
	dir, err := regionalDir(testRegion)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []spotsh.InstanceID{"mvm-active", "mvm-expired", "mvm-missing", "mvm-suspended", "mvm-terminating"} {
		newInstanceRecord(t, id)
	}
	if err := os.WriteFile(filepath.Join(dir, "mvm-expired", "identity"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".build-lock"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, ".launch-stage"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "mvm-active"), filepath.Join(dir, "mvm-link")); err != nil {
		t.Fatal(err)
	}

	p := New()
	instances, err := p.ListInstances(t.Context(), testRegion)
	if err != nil {
		t.Fatal(err)
	}
	var ids []spotsh.InstanceID
	var states []spotsh.InstanceState
	for _, inst := range instances {
		ids = append(ids, inst.ID())
		state, err := inst.State()
		if err != nil {
			t.Fatal(err)
		}
		states = append(states, state)
		if got := inst.SourceImageID(); got != testOwnedImage {
			t.Errorf("SourceImageID() = %q, want %q", got, testOwnedImage)
		}
		if name, err := inst.Name(); name != "" || err != nil {
			t.Errorf("Name() = %q, %v", name, err)
		}
		if details, err := inst.Details(t.Context()); details != "" || err != nil {
			t.Errorf("Details() = %q, %v", details, err)
		}
	}
	if !slices.Equal(ids, []spotsh.InstanceID{"mvm-active", "mvm-suspended"}) ||
		!slices.Equal(states, []spotsh.InstanceState{spotsh.InstanceStateRunning, spotsh.InstanceStateSuspended}) {
		t.Fatalf("instances = %v with states %v", ids, states)
	}
	if _, err := os.Stat(filepath.Join(dir, "mvm-expired")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("confirmed terminated record: expected removal, got %v", err)
	}
	for _, name := range []string{"mvm-missing", "mvm-terminating", "mvm-link", ".launch-stage", ".build-lock"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err != nil {
			t.Errorf("record %s: %v", name, err)
		}
	}

	denyRead.Store(true)
	instances, err = p.ListInstances(t.Context(), testRegion)
	if instances != nil || !apiErrorIs(err, "AccessDeniedException") || !strings.Contains(err.Error(), "mvm-missing") {
		t.Fatalf("failed discovery = %v, %v", instances, err)
	}
	if reads := runningReads.Load(); reads != 2 {
		t.Errorf("active instance read %d times, want 2", reads)
	}
}

func TestMicroVMInstanceLookupOffline(t *testing.T) {
	var requests atomic.Int32
	handler := func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch r.Method + " " + r.URL.Path {
		case "GET " + testMicrovmsPath + "mvm-selected":
			writeMicroVMDescription(w, "mvm-selected", types.MicrovmStateSuspending)
		case "GET " + testMicrovmsPath + "mvm-foreign":
			imageAPIError(w, http.StatusNotFound, "ResourceNotFoundException")
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	}
	localLambda(t, handler)
	selected := newInstanceRecord(t, "mvm-selected")
	foreign := newInstanceRecord(t, "mvm-foreign")
	if err := os.Symlink(selected, filepath.Join(filepath.Dir(selected), "mvm-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(selected), "mvm-file"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	p := New()
	ctx := t.Context()
	inst, err := p.LookupInstance(ctx, testRegion, "mvm-selected")
	if err != nil || inst == nil || inst.ID() != "mvm-selected" || inst.SourceImageID() != testOwnedImage {
		t.Fatalf("exact lookup = %v, %v", inst, err)
	}
	if state, err := inst.State(); state != spotsh.InstanceStateSuspending || err != nil {
		t.Errorf("exact lookup state = %q, %v", state, err)
	}
	if inst, err := p.LookupInstance(ctx, testRegion, "mvm-foreign"); inst != nil || !apiErrorIs(err, "ResourceNotFoundException") {
		t.Errorf("foreign lookup = %v, %v", inst, err)
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Errorf("foreign record: %v", err)
	}

	for _, id := range []spotsh.InstanceID{"mvm-unmanaged", "mvm-link", "mvm-file"} {
		if inst, err := p.LookupInstance(ctx, testRegion, id); inst != nil || !errors.Is(err, errUnmanagedInstance) {
			t.Errorf("unmanaged lookup for %q = %v, %v", id, inst, err)
		}
	}
	for _, id := range []spotsh.InstanceID{"", "../mvm-selected", "some/id", "mvm-selected\\"} {
		if inst, err := p.LookupInstance(ctx, testRegion, id); inst != nil || !errors.Is(err, errInvalidInstanceID) {
			t.Errorf("invalid lookup for %q = %v, %v", id, inst, err)
		}
	}
	if inst, err := p.LookupInstance(ctx, "../us-east-1", "mvm-selected"); inst != nil || err == nil {
		t.Errorf("lookup in invalid region = %v, %v", inst, err)
	}
	if instances, err := p.ListInstances(ctx, testWest); len(instances) != 0 || err != nil {
		t.Errorf("list with no records = %v, %v", instances, err)
	}
	if instances, err := p.ListInstances(ctx, "../us-east-1"); instances != nil || err == nil {
		t.Errorf("list in invalid region = %v, %v", instances, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if instances, err := p.ListInstances(canceled, testRegion); instances != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("canceled list = %v, %v", instances, err)
	}
	if inst, err := p.LookupInstance(canceled, testRegion, "mvm-selected"); inst != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("canceled lookup = %v, %v", inst, err)
	}
	if n := requests.Load(); n != 2 {
		t.Errorf("made %d API calls, want 2 exact lookups", n)
	}
}

func TestMicroVMInstanceMismatchedIDOffline(t *testing.T) {
	handler := func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != testMicrovmsPath+"mvm-local" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		writeMicroVMDescription(w, "mvm-other", types.MicrovmStateTerminated)
	}
	localLambda(t, handler)
	dir := newInstanceRecord(t, "mvm-local")
	if instances, err := New().ListInstances(t.Context(), testRegion); instances != nil || !errors.Is(err, errMismatchedInstanceID) {
		t.Errorf("list with mismatched service ID = %v, %v", instances, err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("local record: %v", err)
	}
}

type foreignListArgs struct{}

func (foreignListArgs) ProviderID() provider.ProviderID { return "foreign" }

func TestMicroVMListExtrasOffline(t *testing.T) {
	p := New()
	if extras, err := p.ListExtras(t.Context(), testRegion, nil); extras != "" || err != nil {
		t.Errorf("ListExtras(nil) = %q, %v", extras, err)
	}
	if extras, err := p.ListExtras(t.Context(), testRegion, foreignListArgs{}); extras != "" || !errors.Is(err, errListArgsType) {
		t.Errorf("ListExtras(foreign args) = %q, %v", extras, err)
	}
}
