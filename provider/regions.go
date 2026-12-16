/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package provider

import (
	"context"
	"fmt"
	"iter"

	"golang.org/x/sync/errgroup"
)

const regionQueryLimit = 8

// RegionResult pairs a successful query result with the region queried.
type RegionResult[T any] struct {
	Region RegionID
	Value  T
}

// QueryRegions calls query for a supplied list of concrete regions, with at
// most eight queries running concurrently. Results arrive in completion order and are
// yielded serially. The first query error is wrapped with its region. An error,
// cancellation, or early exit cancels pending work and joins all workers.
func QueryRegions[T any](ctx context.Context,
	regions []RegionID,
	query func(context.Context, RegionID) (T, error)) iter.Seq2[RegionResult[T], error] {

	return func(yield func(RegionResult[T], error) bool) {
		if err := ctx.Err(); err != nil {
			yield(RegionResult[T]{}, err)
			return
		}
		if len(regions) == 0 {
			return
		}

		queryCtx, cancel := context.WithCancel(ctx)
		group, work := errgroup.WithContext(queryCtx)
		jobs := make(chan RegionID)
		results := make(chan RegionResult[T])
		group.Go(func() error {
			defer close(jobs)
			for _, region := range regions {
				select {
				case jobs <- region:
				case <-work.Done():
					return nil
				}
			}
			return nil
		})
		for range min(len(regions), regionQueryLimit) {
			group.Go(func() error {
				for region := range jobs {
					if work.Err() != nil {
						return nil
					}
					value, err := query(work, region)
					if err != nil {
						return fmt.Errorf("%s: %w", region, err)
					}
					select {
					case results <- RegionResult[T]{Region: region, Value: value}:
					case <-work.Done():
						return nil
					}
				}
				return nil
			})
		}

		var queryErr error
		go func() {
			queryErr = group.Wait()
			close(results)
		}()
		defer func() {
			cancel()
			// wait until the channel is closed
			for range results {
			}
		}()
		for result := range results {
			if !yield(result, nil) {
				return
			}
		}
		if queryErr == nil {
			queryErr = ctx.Err()
		}
		if queryErr != nil {
			yield(RegionResult[T]{}, queryErr)
		}
	}
}
