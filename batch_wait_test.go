package fishaudio

import (
	"context"
	"errors"
	"testing"
	"time"
)

func fastPoll(t *testing.T) {
	saved := batchPoll
	batchPoll = 10 * time.Millisecond
	t.Cleanup(func() { batchPoll = saved })
}

// The summary says completed, the full read is older and does not: Wait
// goes on until the full read agrees, as the other SDKs do.
func TestBatchWait_TheFullReadMustAgree(t *testing.T) {
	fastPoll(t)
	running := `{"batch_id":"b1","completed":false,"queued":1,"running":1}`
	done := `{"batch_id":"b1","completed":true,"passed":2,"run_count":3,"runs":[]}`
	rec, client := newRecorder(t, reply(200, running), reply(200, done), reply(200, running), reply(200, done), reply(200, done))
	batch, err := client.Agents.Tests.Batches.Wait(context.Background(), "a1", "b1")
	if err != nil || batch.Passed != 2 || rec.n() != 5 {
		t.Fatalf("batch %+v err %v after %d reads", batch, err, rec.n())
	}
	queries := ""
	for _, r := range rec.get() {
		queries += r.query + "|"
	}
	if queries != "include_runs=false|include_runs=false||include_runs=false||" {
		t.Errorf("reads %q", queries)
	}
}

func TestBatchWait_Stops(t *testing.T) {
	fastPoll(t)
	_, client := newRecorder(t, reply(200, `{"batch_id":"b1","completed":false,"queued":4,"running":1}`))

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := client.Agents.Tests.Batches.Wait(ctx, "a1", "b1")
	var timeout *BatchTimeoutError
	if !errors.As(err, &timeout) || timeout.Batch.Queued != 4 || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err %v, want a BatchTimeoutError with the last batch", err)
	}

	canceled, stop := context.WithCancel(context.Background())
	time.AfterFunc(30*time.Millisecond, stop)
	if _, err := client.Agents.Tests.Batches.Wait(canceled, "a1", "b1"); !errors.Is(err, context.Canceled) || errors.As(err, &timeout) {
		t.Fatalf("err %v, want context.Canceled", err)
	}
}
