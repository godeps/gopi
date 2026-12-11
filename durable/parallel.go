package durable

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"

	"github.com/godeps/gopi"
)

// TryParallelTools is deliberately all-or-nothing at the classification
// boundary. Unknown or mixed batches fall back to the serial executor. The
// SQL claims and receipts are still per operation, and any failed receipt
// blocks the next model step. Classification must be side-effect-free.
func (r *Run) TryParallelTools(ctx context.Context, step, count int) ([]gopi.ToolResult, bool, error) {
	max := r.opts.MaxParallel
	if r.opts.ParallelRead == nil || max < 2 || count < 2 {
		return nil, false, nil
	}
	if max > 64 {
		max = 64
	}
	var saved gopi.ModelStep
	err := r.transaction(ctx, func(tx *sql.Tx) error {
		var raw string
		if e := tx.QueryRowContext(ctx, r.s.q("SELECT response FROM gopi_model_steps WHERE run_id=? AND step=? AND state='done'"), r.id, step).Scan(&raw); e != nil {
			return e
		}
		if json.Unmarshal([]byte(raw), &saved) != nil || saved.Validate() != nil || len(saved.Tools) != count {
			return ErrChanged
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	for i, in := range saved.Tools {
		if r.opts.Delegation != nil && isDelegation(in.Name) {
			return nil, false, nil
		}
		allowed, e := r.opts.ParallelRead(ctx, r.ref(step, i), gopi.ToolIntent{Name: in.Name, Args: append(json.RawMessage(nil), in.Args...)})
		if e != nil {
			return nil, false, e
		}
		if !allowed {
			return nil, false, nil
		}
	}
	result := make([]gopi.ToolResult, count)
	errs := make([]error, count)
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range min(max, count) {
		wg.Go(func() {
			for i := range jobs {
				if e := ctx.Err(); e != nil {
					errs[i] = e
					continue
				}
				result[i], errs[i] = r.tool(ctx, step, i, true)
			}
		})
	}
	for i := range count {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	return result, true, errors.Join(errs...)
}

var _ gopi.ParallelToolCheckpoints = (*Run)(nil)
