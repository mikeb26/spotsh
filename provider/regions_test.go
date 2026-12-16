/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package provider

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

func TestQueryRegionsLimit(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()

	regions := make([]RegionID, 20)
	for i := range regions {
		regions[i] = RegionID(fmt.Sprintf("region-%d", i))
	}
	started := make(chan struct{}, len(regions))
	release := make(chan struct{})
	var active, maxActive atomic.Int32
	query := func(work context.Context, region RegionID) (string, error) {
		defer active.Add(-1)
		count := active.Add(1)
		for current := maxActive.Load(); count > current; current = maxActive.Load() {
			if maxActive.CompareAndSwap(current, count) {
				break
			}
		}
		started <- struct{}{}
		select {
		case <-release:
			return string(region), nil
		case <-work.Done():
			return "", work.Err()
		}
	}
	finished := make(chan struct{})
	got := make(map[RegionID]string)
	go func() {
		defer close(finished)
		for result, err := range QueryRegions(ctx, regions, query) {
			if err != nil {
				t.Error(err)
				return
			}
			got[result.Region] = result.Value
		}
	}()
	for range 8 {
		select {
		case <-started:
		case <-ctx.Done():
			<-finished
			t.Fatal("eight blocked regional queries did not overlap")
		}
	}
	close(release)
	<-finished
	if maxActive.Load() != 8 || active.Load() != 0 || len(got) != len(regions) {
		t.Fatalf("peak = %d, active = %d, results = %d", maxActive.Load(), active.Load(), len(got))
	}
	for _, region := range regions {
		if got[region] != string(region) {
			t.Errorf("result for %s = %q", region, got[region])
		}
	}
}

func TestQueryRegionsStopsAndJoins(t *testing.T) {
	for _, mode := range []string{"break", "cancel", "failure"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			regions := []RegionID{"blocked", "trigger"}
			started := make(chan struct{})
			var active atomic.Int32
			failure := errors.New("lookup failed")
			query := func(work context.Context, region RegionID) (RegionID, error) {
				active.Add(1)
				defer active.Add(-1)
				if region == "blocked" {
					close(started)
					<-work.Done()
					return "", work.Err()
				}
				select {
				case <-started:
				case <-work.Done():
					return "", work.Err()
				}
				if mode == "failure" {
					return "", failure
				}
				return region, nil
			}

			var terminal error
			var successes int
			for result, err := range QueryRegions(ctx, regions, query) {
				if err != nil {
					terminal = err
					continue
				}
				if result.Region != "trigger" || result.Value != "trigger" {
					t.Errorf("unexpected result %+v", result)
				}
				successes++
				if mode == "break" {
					break
				}
				cancel()
			}
			if active.Load() != 0 {
				t.Fatal("iterator returned with active workers")
			}
			switch mode {
			case "break":
				if terminal != nil || successes != 1 {
					t.Fatalf("got %d successes and error %v", successes, terminal)
				}
			case "cancel":
				if !errors.Is(terminal, context.Canceled) || successes != 1 {
					t.Fatalf("got %d successes and error %v", successes, terminal)
				}
			case "failure":
				if !errors.Is(terminal, failure) || terminal.Error() != "trigger: lookup failed" || successes != 0 {
					t.Fatalf("got %d successes and error %v", successes, terminal)
				}
			}
		})
	}
}

func TestQueryRegionsEmptyOrCanceled(t *testing.T) {
	query := func(context.Context, RegionID) (string, error) {
		t.Error("unexpected regional query")
		return "", nil
	}
	for result, err := range QueryRegions(t.Context(), nil, query) {
		t.Errorf("empty region list yielded %+v, %v", result, err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var terminal error
	for _, err := range QueryRegions(ctx, []RegionID{"unused"}, query) {
		terminal = err
	}
	if !errors.Is(terminal, context.Canceled) {
		t.Errorf("pre-canceled iterator returned %v", terminal)
	}
}
