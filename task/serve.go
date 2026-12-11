package task

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/godeps/gopi/durable"
)

type ServeOptions struct {
	Concurrency  int
	PollInterval time.Duration
	// OnOutcome runs once for each nonempty RunOnce outcome, including blocked
	// or failed tasks, and can be called concurrently. It is not an event ledger.
	OnOutcome func(Outcome, error)
}

// Serve runs a bounded pool of workers until ctx ends or an infrastructure
// error prevents safe progress. A settled task failure/blocked result is
// reported but does not stop unrelated work. No daemon is started implicitly.
func (w *Worker) Serve(ctx context.Context, o ServeOptions) error {
	if o.Concurrency < 1 || o.Concurrency > 256 || o.PollInterval < 10*time.Millisecond || o.PollInterval > time.Minute {
		return errors.New("invalid worker pool size or poll interval")
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var wg sync.WaitGroup
	for i := 0; i < o.Concurrency; i++ {
		cfg := w.cfg
		cfg.WorkerID = fmt.Sprintf("%s/%d", cfg.WorkerID, i)
		worker := &Worker{cfg: cfg}
		wg.Go(func() {
			for ctx.Err() == nil {
				outcome, err := worker.RunOnce(ctx)
				if errors.Is(err, durable.ErrNoTask) {
					timer := time.NewTimer(o.PollInterval)
					select {
					case <-ctx.Done():
						timer.Stop()
						return
					case <-timer.C:
					}
					continue
				}
				if o.OnOutcome != nil && outcome.TaskID != "" {
					o.OnOutcome(outcome, err)
				}
				if ctx.Err() != nil {
					return
				}
				if err != nil && !outcome.State.Terminal() && outcome.State != durable.Blocked {
					cancel(err)
					return
				}
			}
		})
	}
	wg.Wait()
	return context.Cause(ctx)
}
