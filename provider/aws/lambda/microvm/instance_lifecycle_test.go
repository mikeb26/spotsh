/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package microvm

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/lambdamicrovms/types"

	"github.com/mikeb26/spotsh"
)

const (
	lifecycleVM       = "mvm-lifecycle"
	lifecycleVMPath   = testMicrovmsPath + lifecycleVM
	lifecycleIdentity = "test identity"
)

func lifecycleInstance(t *testing.T, handler http.HandlerFunc) (spotsh.Instance, string) {
	t.Helper()
	localLambda(t, handler)
	key := filepath.Join(newInstanceRecord(t, lifecycleVM), "identity")
	if err := os.WriteFile(key, []byte(lifecycleIdentity), 0600); err != nil {
		t.Fatal(err)
	}
	inst, err := New().LookupInstance(t.Context(), testRegion, lifecycleVM)
	if err != nil {
		t.Fatal(err)
	}
	return inst, key
}

func checkLifecycleIdentity(t *testing.T, key string) {
	t.Helper()
	content, err := os.ReadFile(key)
	if err != nil {
		t.Fatalf("read preserved identity: %v", err)
	}
	if string(content) != lifecycleIdentity {
		t.Fatal("identity contents changed")
	}
}

type suspendResumeFixture struct {
	t        *testing.T
	suspends atomic.Int32
	resumes  atomic.Int32
	resuming chan struct{}
}

func (f *suspendResumeFixture) serveHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method + " " + r.URL.Path {
	case "GET " + lifecycleVMPath:
		state := types.MicrovmStateRunning
		switch {
		case f.resumes.Load() == 2:
			state = types.MicrovmStatePending
		case f.suspends.Load() > 0:
			state = types.MicrovmStateSuspended
		}
		writeMicroVMDescription(w, lifecycleVM, state)
	case "POST " + lifecycleVMPath + "/suspend":
		if f.suspends.Add(1) > 1 {
			imageAPIError(w, http.StatusConflict, "ConflictException")
			return
		}
		w.WriteHeader(http.StatusAccepted)
	case "POST " + lifecycleVMPath + "/resume":
		switch f.resumes.Add(1) {
		case 1:
			select {
			case <-f.resuming:
				w.WriteHeader(http.StatusAccepted)
			case <-r.Context().Done():
			}
		case 2:
			close(f.resuming)
			imageAPIError(w, http.StatusConflict, "ConflictException")
		default:
			f.t.Errorf("unexpected repeat resume: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	default:
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusBadRequest)
	}
}

func TestMicroVMInstanceSuspendResumeOffline(t *testing.T) {
	fixture := &suspendResumeFixture{t: t, resuming: make(chan struct{})}
	inst, key := lifecycleInstance(t, fixture.serveHTTP)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for range 2 {
		if err := inst.Suspend(ctx); err != nil {
			t.Fatalf("Suspend() = %v", err)
		}
		checkLifecycleIdentity(t, key)
	}
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- inst.Resume(ctx) }()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Errorf("Resume() = %v", err)
		}
	}
	checkLifecycleIdentity(t, key)
	if inst.ID() != lifecycleVM || inst.SourceImageID() != testOwnedImage {
		t.Errorf("instance ID or source image changed after suspend/resume")
	}
}

type terminateScenario struct {
	name         string
	deleteStatus int
	deleteCode   string
	readStatus   int
	state        types.MicrovmState
	mismatched   bool
	removed      bool
}

type terminateFixture struct {
	terminateScenario
	t       *testing.T
	deletes atomic.Int32
	reads   atomic.Int32
}

func (f *terminateFixture) serveHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method + " " + r.URL.Path {
	case "GET " + lifecycleVMPath:
		if f.reads.Add(1) == 1 {
			writeMicroVMDescription(w, lifecycleVM, types.MicrovmStateRunning)
			return
		}
		if f.readStatus == http.StatusNotFound {
			imageAPIError(w, http.StatusNotFound, "ResourceNotFoundException")
			return
		}
		id := lifecycleVM
		if f.mismatched {
			id = "mvm-other"
		}
		writeMicroVMDescription(w, id, f.state)
	case "DELETE " + lifecycleVMPath:
		f.deletes.Add(1)
		if f.deleteCode == "" {
			w.WriteHeader(f.deleteStatus)
			return
		}
		imageAPIError(w, f.deleteStatus, f.deleteCode)
	default:
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusBadRequest)
	}
}

func (s terminateScenario) run(t *testing.T) {
	fixture := &terminateFixture{t: t, terminateScenario: s}
	inst, key := lifecycleInstance(t, fixture.serveHTTP)
	err := inst.Terminate(t.Context())
	if s.removed {
		if err != nil {
			t.Fatalf("Terminate() = %v", err)
		}
		if _, err := os.Stat(filepath.Dir(key)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("record survived termination: %v", err)
		}
	} else {
		if !apiErrorIs(err, s.deleteCode) {
			t.Errorf("Terminate() = %v, want %s", err, s.deleteCode)
		}
		checkLifecycleIdentity(t, key)
	}
	wantReads := int32(1)
	if s.deleteStatus == http.StatusConflict {
		wantReads++
	}
	if fixture.deletes.Load() != 1 || fixture.reads.Load() != wantReads {
		t.Errorf("got %d deletes and %d reads, want 1 delete and %d reads",
			fixture.deletes.Load(), fixture.reads.Load(), wantReads)
	}
}

func TestMicroVMInstanceTerminateOffline(t *testing.T) {
	for _, test := range []terminateScenario{
		{name: "accepted", deleteStatus: http.StatusAccepted, removed: true},
		{name: "denied", deleteStatus: http.StatusForbidden, deleteCode: "AccessDeniedException"},
		{name: "not found", deleteStatus: http.StatusNotFound, deleteCode: "ResourceNotFoundException"},
		{name: "terminating", deleteStatus: http.StatusConflict, deleteCode: "ConflictException", state: types.MicrovmStateTerminating, removed: true},
		{name: "terminated", deleteStatus: http.StatusConflict, deleteCode: "ConflictException", state: types.MicrovmStateTerminated, removed: true},
		{name: "resume in progress", deleteStatus: http.StatusConflict, deleteCode: "ConflictException", state: types.MicrovmStatePending},
		{name: "unconfirmed", deleteStatus: http.StatusConflict, deleteCode: "ConflictException", readStatus: http.StatusNotFound},
		{name: "mismatched ID", deleteStatus: http.StatusConflict, deleteCode: "ConflictException", state: types.MicrovmStateTerminated, mismatched: true},
	} {
		t.Run(test.name, test.run)
	}
}

func TestMicroVMInstanceCaptureUnsupported(t *testing.T) {
	inst := newInstance(nil, testRegion, lifecycleVM, testOwnedImage, types.MicrovmStateRunning)
	if image, err := inst.CreateImage(t.Context(), "image", ""); image != nil || !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("CreateImage() = %v, %v", image, err)
	}
}
