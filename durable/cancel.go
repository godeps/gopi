package durable

import (
	"context"
	"database/sql"
	"errors"
)

var ErrCancellationRequested = errors.New("gopi: cancellation requested")

const cancelSchema = `
CREATE TABLE IF NOT EXISTS gopi_task_cancellations(task_id TEXT PRIMARY KEY,requested BIGINT NOT NULL);
`

// RequestCancellation persists an idempotent cancellation barrier. For active
// tasks the owner can settle already-started operations, but no new effect
// can be claimed after this commit. An unknown effect is never declared
// cancelled just because the user requested it.
func (s *Store) RequestCancellation(ctx context.Context, id string) (TaskState, error) {
	var state TaskState
	err := s.taskTx(ctx, func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, s.q("UPDATE gopi_tasks SET epoch=epoch WHERE id=?"), id)
		if e != nil {
			return e
		}
		n, e := res.RowsAffected()
		if e != nil {
			return e
		}
		if n != 1 {
			return sql.ErrNoRows
		}
		if e = tx.QueryRowContext(ctx, s.q("SELECT state FROM gopi_tasks WHERE id=?"), id).Scan(&state); e != nil {
			return e
		}
		if state.Terminal() {
			return nil
		}
		now, e := s.now(ctx, tx)
		if e != nil {
			return e
		}
		res, e = tx.ExecContext(ctx, s.q("INSERT INTO gopi_task_cancellations(task_id,requested) VALUES(?,?) ON CONFLICT(task_id) DO NOTHING"), id, now)
		if e != nil {
			return e
		}
		n, e = res.RowsAffected()
		if e != nil {
			return e
		}
		if n == 1 {
			if _, e = s.addTaskEvent(ctx, tx, id, "cancel_requested", state, now); e != nil {
				return e
			}
		}
		if state == Running {
			return nil
		}
		if e = s.ensureSettled(ctx, tx, id, false); e != nil {
			if errors.Is(e, ErrUnknown) {
				return nil
			}
			return e
		}
		_, e = tx.ExecContext(ctx, s.q("UPDATE gopi_tasks SET state='cancelled',worker='',lease_until=0,wake_at=0,wait_name='',updated=? WHERE id=?"), now, id)
		if e != nil {
			return e
		}
		state = Cancelled
		if _, e = s.addTaskEvent(ctx, tx, id, "cancelled", state, now); e != nil {
			return e
		}
		if e = s.finishConversationTurn(ctx, tx, id, state, nil); e != nil {
			return e
		}
		return s.wakeParent(ctx, tx, id, now)
	})
	if err != nil {
		return "", err
	}
	return state, nil
}
func (s *Store) checkCancellation(ctx context.Context, tx *sql.Tx, id string) error {
	var n int
	if e := tx.QueryRowContext(ctx, s.q("SELECT count(*) FROM gopi_task_cancellations WHERE task_id=?"), id).Scan(&n); e != nil {
		return e
	}
	if n != 0 {
		return ErrCancellationRequested
	}
	return nil
}
func (r *Run) checkCancellation(ctx context.Context, tx *sql.Tx) error {
	if r.lease == nil {
		return nil
	}
	return r.s.checkCancellation(ctx, tx, r.id)
}
