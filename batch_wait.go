package fishaudio

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// batchPoll is how long Wait pauses between two reads of a batch, and
// batchWait how long it waits in all when ctx has no deadline.
var (
	batchPoll = 3 * time.Second
	batchWait = 30 * time.Minute
)

// BatchTimeoutError is a test batch still running when Wait stops waiting.
// The batch goes on running: call Wait again to keep waiting, or
// Agents.Tests.Batches.Cancel to drop the runs that have not started.
// errors.Is(err, context.DeadlineExceeded) is true.
type BatchTimeoutError struct {
	// Batch is the batch as last read.
	Batch *AgentTestBatch
	msg   string
}

func (e *BatchTimeoutError) Error() string { return e.msg }

// Timeout reports true.
func (e *BatchTimeoutError) Timeout() bool { return true }

// Is reports whether target is context.DeadlineExceeded.
func (e *BatchTimeoutError) Is(target error) bool { return target == context.DeadlineExceeded }

// IsFishAudioError marks it as an error of the SDK.
func (e *BatchTimeoutError) IsFishAudioError() {}

// Wait waits until every run of a test batch has finished, and returns the
// batch with its counts and its runs. A completed batch is not a passed one:
// compare Passed with RunCount, and look at Failed, Errors and Cancelled.
//
//	batch, err := client.Agents.Tests.Batches.Create(ctx, agentID, &fishaudio.TestsBatchesCreateParams{All: fishaudio.Value(true)})
//	…
//	batch, err = client.Agents.Tests.Batches.Wait(ctx, agentID, batch.BatchID)
//	fmt.Printf("%d of %d passed\n", batch.Passed, batch.RunCount)
//
// It reads the batch every 3 seconds. It stops at ctx's deadline, or after
// 30 minutes when ctx has none, with a *BatchTimeoutError that holds the
// batch as last read. When the deadline comes before any read has answered,
// the error is that read's timeout; errors.Is(err, context.DeadlineExceeded)
// is true for both. opts apply to each read, except that Wait sets
// include_runs itself.
//
// Wait is not an operation of the API: it is built on Get, as in the Python
// and TypeScript SDKs.
func (s *AgentsTestsBatchesService) Wait(ctx context.Context, agentID string, batchID string, opts ...RequestOptions) (*AgentTestBatch, error) {
	for _, o := range opts {
		for k := range o.AdditionalQueryParams {
			if k == "include_runs" {
				return nil, inputErrorf("fishaudio: Wait sets include_runs itself: leave it out of AdditionalQueryParams")
			}
		}
	}
	limit := batchWait
	if deadline, ok := ctx.Deadline(); ok {
		limit = time.Until(deadline)
	}
	waitCtx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	timedOut := func(batch *AgentTestBatch) error {
		return &BatchTimeoutError{Batch: batch, msg: fmt.Sprintf(
			"test batch %s was not read as finished within %s (last read: %d runs queued, %d running). It goes on; call Wait again to keep waiting",
			batchID, limit.Round(time.Second), batch.Queued, batch.Running)}
	}
	var last *AgentTestBatch
	// stopped is the error of a read that failed: a timeout with the last
	// batch when the wait ran out after a read had answered.
	stopped := func(err error) error {
		if last != nil && waitCtx.Err() != nil && !errors.Is(ctx.Err(), context.Canceled) {
			return timedOut(last)
		}
		return err
	}
	for {
		batch, err := s.Get(waitCtx, agentID, batchID, &TestsBatchesGetParams{IncludeRuns: Value(false)}, opts...)
		if err != nil {
			return nil, stopped(err)
		}
		last = batch
		if batch.Completed {
			// This read can be older than the one before.
			full, err := s.Get(waitCtx, agentID, batchID, nil, opts...)
			if err != nil {
				return nil, stopped(err)
			}
			if full.Completed {
				return full, nil
			}
			last = full
		}
		timer := time.NewTimer(batchPoll)
		select {
		case <-waitCtx.Done():
			timer.Stop()
			if errors.Is(ctx.Err(), context.Canceled) {
				return nil, ctx.Err()
			}
			return nil, timedOut(last)
		case <-timer.C:
		}
	}
}
