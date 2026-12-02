package fishaudio

import (
	"context"
	"errors"
	"testing"
)

// ownDoneContext is a caller's own context type: it has its own Done and Err
// and takes its values from a parent that is still open. On Go 1.22,
// context.Cause of such a context is the open parent's cause, nil, while
// Err already reports context.Canceled.
type ownDoneContext struct {
	context.Context // the open parent, for Value and Deadline
	done            chan struct{}
}

func (c ownDoneContext) Done() <-chan struct{} { return c.done }
func (c ownDoneContext) Err() error {
	select {
	case <-c.done:
		return context.Canceled
	default:
		return nil
	}
}

func TestContextError_OwnContextTypeWithoutCause(t *testing.T) {
	parent, cancelParent := context.WithCancel(context.Background())
	defer cancelParent()
	ctx := ownDoneContext{Context: parent, done: make(chan struct{})}
	if err := contextError(ctx); err != nil {
		t.Fatalf("contextError() of an open context = %v, want nil", err)
	}
	close(ctx.done)
	if err := contextError(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("contextError() = %v, want it to match %v (Cause is %v)", err, context.Canceled, context.Cause(ctx))
	}
}
