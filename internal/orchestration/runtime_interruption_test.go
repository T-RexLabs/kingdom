package orchestration

import (
	"context"
	"errors"
	"testing"
)

func TestRuntimeStopContextNamesKingdomsStopAsTheCause(t *testing.T) {
	t.Run("runtime stop", func(t *testing.T) {
		ctx, stop := runtimeStopContext(context.Background())
		stop()
		if !errors.Is(context.Cause(ctx), errRuntimeStopping) {
			t.Fatalf("cause=%v", context.Cause(ctx))
		}
	})
	t.Run("parent cancelled", func(t *testing.T) {
		parent, cancel := context.WithCancel(context.Background())
		ctx, stop := runtimeStopContext(parent)
		defer stop()
		cancel()
		<-ctx.Done()
		if !errors.Is(context.Cause(ctx), errRuntimeStopping) {
			t.Fatalf("cause=%v", context.Cause(ctx))
		}
	})
	t.Run("work cancelled on its own", func(t *testing.T) {
		ctx, stop := runtimeStopContext(context.Background())
		defer stop()
		execution, cancelExecution := context.WithCancel(ctx)
		cancelExecution()
		if errors.Is(context.Cause(execution), errRuntimeStopping) {
			t.Fatal("an attempt's own cancellation was taken for Kingdom's stop")
		}
	})
}
