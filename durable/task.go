package durable

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrNoTask            = errors.New("gopi: no eligible task")
	ErrLeaseLost         = errors.New("gopi: task lease lost")
	ErrTaskState         = errors.New("gopi: task state does not permit transition")
	ErrTaskLeaseRequired = errors.New("gopi: task requires a fenced checkpoint owner")
)

type TaskState string

const (
	Queued    TaskState = "queued"
	Running   TaskState = "running"
	Waiting   TaskState = "waiting"
	Sleeping  TaskState = "sleeping"
	Blocked   TaskState = "blocked"
	Succeeded TaskState = "succeeded"
	Failed    TaskState = "failed"
	Cancelled TaskState = "cancelled"
)

func (s TaskState) Terminal() bool { return s == Succeeded || s == Failed || s == Cancelled }

// TaskSpec pins the logical request and the code version for recovery.
// IDs, parent links, input, and binding must be tenant-scoped by the caller.
type TaskSpec struct {
	ID, ParentID, Binding, Version string
	Request                        json.RawMessage
}
type Task struct {
	TaskSpec
	State                TaskState
	Worker               string
	Epoch                int64
	LeaseUntilMS         int64
	WakeAtMS             int64
	WaitName             string
	Result               json.RawMessage
	CreatedMS, UpdatedMS int64
}
type Lease struct {
	TaskID, Worker string
	Epoch          int64
}
type TaskEvent struct {
	Sequence int64
	Kind     string
	State    TaskState
	AtMS     int64
}

const taskSchema = `
CREATE TABLE IF NOT EXISTS gopi_tasks(id TEXT PRIMARY KEY,parent_id TEXT NOT NULL,binding TEXT NOT NULL,version TEXT NOT NULL,request TEXT NOT NULL,state TEXT NOT NULL,worker TEXT NOT NULL DEFAULT '',epoch BIGINT NOT NULL DEFAULT 0,lease_until BIGINT NOT NULL DEFAULT 0,wake_at BIGINT NOT NULL DEFAULT 0,wait_name TEXT NOT NULL DEFAULT '',result TEXT NOT NULL DEFAULT '',created BIGINT NOT NULL,updated BIGINT NOT NULL,event_seq BIGINT NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS gopi_tasks_claim ON gopi_tasks(version,state,wake_at,lease_until,created);
CREATE INDEX IF NOT EXISTS gopi_tasks_children ON gopi_tasks(parent_id,created);
CREATE TABLE IF NOT EXISTS gopi_task_events(task_id TEXT NOT NULL,seq BIGINT NOT NULL,kind TEXT NOT NULL,state TEXT NOT NULL,at_ms BIGINT NOT NULL,PRIMARY KEY(task_id,seq));
CREATE TABLE IF NOT EXISTS gopi_task_signals(task_id TEXT NOT NULL,id TEXT NOT NULL,name TEXT NOT NULL,payload TEXT NOT NULL,seq BIGINT NOT NULL,consumed_by TEXT NOT NULL DEFAULT '',PRIMARY KEY(task_id,id));
CREATE UNIQUE INDEX IF NOT EXISTS gopi_task_signal_reads ON gopi_task_signals(task_id,consumed_by) WHERE consumed_by<>'';
`
const taskFields = "id,parent_id,binding,version,request,state,worker,epoch,lease_until,wake_at,wait_name,result,created,updated"

type rowScanner interface{ Scan(...any) error }

func scanTask(r rowScanner) (Task, error) {
	var t Task
	var req, result string
	err := r.Scan(&t.ID, &t.ParentID, &t.Binding, &t.Version, &req, &t.State, &t.Worker, &t.Epoch, &t.LeaseUntilMS, &t.WakeAtMS, &t.WaitName, &result, &t.CreatedMS, &t.UpdatedMS)
	t.Request = json.RawMessage(req)
	if result != "" {
		t.Result = json.RawMessage(result)
	}
	return t, err
}
func (s *Store) clock() string {
	if s.postgres {
		return "CAST(EXTRACT(EPOCH FROM clock_timestamp())*1000 AS BIGINT)"
	}
	return "CAST(unixepoch('subsec')*1000 AS INTEGER)"
}
func (s *Store) now(ctx context.Context, tx *sql.Tx) (int64, error) {
	var v int64
	err := tx.QueryRowContext(ctx, "SELECT "+s.clock()).Scan(&v)
	return v, err
}
func (s *Store) taskTx(ctx context.Context, f func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = f(tx); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Store) addTaskEvent(ctx context.Context, tx *sql.Tx, id, kind string, state TaskState, now int64) (int64, error) {
	var seq int64
	err := tx.QueryRowContext(ctx, s.q("UPDATE gopi_tasks SET event_seq=event_seq+1 WHERE id=? RETURNING event_seq"), id).Scan(&seq)
	if err != nil {
		return 0, err
	}
	_, err = tx.ExecContext(ctx, s.q("INSERT INTO gopi_task_events(task_id,seq,kind,state,at_ms) VALUES(?,?,?,?,?)"), id, seq, kind, state, now)
	return seq, err
}

// SubmitTask atomically creates the task and its checkpoint identity. Reusing
// a task ID with different immutable input is rejected.
func (s *Store) SubmitTask(ctx context.Context, spec TaskSpec) (Task, error) {
	var out Task
	if strings.TrimSpace(spec.ID) == "" || spec.Binding == "" || spec.Version == "" || spec.ParentID == spec.ID || strings.HasPrefix(spec.ID, "conversation:") || strings.HasPrefix(spec.ID, "child:") || !json.Valid(spec.Request) {
		return out, ErrChanged
	}
	err := s.taskTx(ctx, func(tx *sql.Tx) error { return s.submitTask(ctx, tx, spec, &out) })
	if err != nil {
		return Task{}, err
	}
	return out, nil
}

func (s *Store) submitTask(ctx context.Context, tx *sql.Tx, spec TaskSpec, out *Task) error {

	now, e := s.now(ctx, tx)
	if e != nil {
		return e
	}
	res, e := tx.ExecContext(ctx, s.q("INSERT INTO gopi_tasks(id,parent_id,binding,version,request,state,created,updated) VALUES(?,?,?,?,?,'queued',?,?) ON CONFLICT(id) DO NOTHING"), spec.ID, spec.ParentID, spec.Binding, spec.Version, string(spec.Request), now, now)
	if e != nil {
		return e
	}
	n, e := res.RowsAffected()
	if e != nil {
		return e
	}
	*out, e = scanTask(tx.QueryRowContext(ctx, s.q("SELECT "+taskFields+" FROM gopi_tasks WHERE id=?"), spec.ID))
	if e != nil {
		return e
	}
	if out.ParentID != spec.ParentID || out.Binding != spec.Binding || out.Version != spec.Version || string(out.Request) != string(spec.Request) {
		return ErrChanged
	}
	if n == 0 {
		return nil
	}
	if spec.ParentID != "" {
		var parent TaskState
		if _, e = tx.ExecContext(ctx, s.q("UPDATE gopi_tasks SET epoch=epoch WHERE id=?"), spec.ParentID); e != nil {
			return e
		}
		if e = tx.QueryRowContext(ctx, s.q("SELECT state FROM gopi_tasks WHERE id=?"), spec.ParentID).Scan(&parent); e != nil {
			return e
		}
		if parent.Terminal() {
			return ErrTaskState
		}
	}
	res, e = tx.ExecContext(ctx, s.q("INSERT INTO gopi_runs(id,binding,parent_id) VALUES(?,?,?) ON CONFLICT(id) DO NOTHING"), spec.ID, spec.Binding, spec.ParentID)
	if e != nil {
		return e
	}
	n, e = res.RowsAffected()
	if e != nil {
		return e
	}
	if n != 1 {
		return ErrChanged
	}
	_, e = s.addTaskEvent(ctx, tx, spec.ID, "submitted", Queued, now)
	return e
}

func (s *Store) GetTask(ctx context.Context, id string) (Task, error) {
	return scanTask(s.db.QueryRowContext(ctx, s.q("SELECT "+taskFields+" FROM gopi_tasks WHERE id=?"), id))
}
func (s *Store) Children(ctx context.Context, parent string) ([]Task, error) {
	if parent == "" {
		return nil, ErrChanged
	}
	rows, err := s.db.QueryContext(ctx, s.q("SELECT "+taskFields+" FROM gopi_tasks WHERE parent_id=? ORDER BY created,id"), parent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		t, e := scanTask(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
func validTTL(ttl time.Duration) bool { return ttl >= time.Millisecond && ttl <= 24*time.Hour }
func (s *Store) ClaimTask(ctx context.Context, worker, version string, ttl time.Duration) (Task, Lease, error) {
	return s.claimTask(ctx, "", worker, version, ttl)
}

// ClaimTaskID claims only the specified task, for external schedulers.
func (s *Store) ClaimTaskID(ctx context.Context, id, worker, version string, ttl time.Duration) (Task, Lease, error) {
	if id == "" {
		return Task{}, Lease{}, ErrChanged
	}
	return s.claimTask(ctx, id, worker, version, ttl)
}

func (s *Store) claimTask(ctx context.Context, id, worker, version string, ttl time.Duration) (Task, Lease, error) {

	var out Task
	var lease Lease
	if worker == "" || version == "" || !validTTL(ttl) {
		return out, lease, ErrChanged
	}
	err := s.taskTx(ctx, func(tx *sql.Tx) error {
		now, e := s.now(ctx, tx)
		if e != nil {
			return e
		}
		eligible := "(state='queued' OR (state='sleeping' AND wake_at<=?) OR (state='running' AND lease_until<=?))"
		q := "UPDATE gopi_tasks SET state='running',worker=?,epoch=epoch+1,lease_until=?,wake_at=0,wait_name='',updated=? WHERE id=(SELECT id FROM gopi_tasks WHERE version=? AND " + eligible + " ORDER BY created,id LIMIT 1) AND version=? AND " + eligible + " RETURNING " + taskFields
		args := []any{worker, now + ttl.Milliseconds(), now, version, now, now, version, now, now}
		if id != "" {
			q = "UPDATE gopi_tasks SET state='running',worker=?,epoch=epoch+1,lease_until=?,wake_at=0,wait_name='',updated=? WHERE id=? AND version=? AND " + eligible + " RETURNING " + taskFields
			args = []any{worker, now + ttl.Milliseconds(), now, id, version, now, now}
		}
		out, e = scanTask(tx.QueryRowContext(ctx, s.q(q), args...))
		if errors.Is(e, sql.ErrNoRows) {
			return ErrNoTask
		}
		if e != nil {
			return e
		}
		lease = Lease{TaskID: out.ID, Worker: worker, Epoch: out.Epoch}
		_, e = s.addTaskEvent(ctx, tx, out.ID, "claimed", Running, now)
		return e
	})
	if err != nil {
		return Task{}, Lease{}, err
	}
	return out, lease, nil
}

// fence obtains the task row lock before the run lock. The database clock
// prevents skewed worker clocks from extending an expired lease.
func (s *Store) fence(ctx context.Context, tx *sql.Tx, l Lease) error {
	if l.TaskID == "" || l.Worker == "" || l.Epoch <= 0 {
		return ErrLeaseLost
	}
	res, err := tx.ExecContext(ctx, s.q("UPDATE gopi_tasks SET epoch=epoch WHERE id=? AND worker=? AND epoch=? AND state='running' AND lease_until>"+s.clock()), l.TaskID, l.Worker, l.Epoch)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrLeaseLost
	}
	return nil
}
func (s *Store) RenewTask(ctx context.Context, l Lease, ttl time.Duration) error {
	if !validTTL(ttl) {
		return ErrChanged
	}
	return s.taskTx(ctx, func(tx *sql.Tx) error {
		if e := s.fence(ctx, tx, l); e != nil {
			return e
		}
		_, e := tx.ExecContext(ctx, s.q("UPDATE gopi_tasks SET lease_until="+s.clock()+"+? WHERE id=?"), ttl.Milliseconds(), l.TaskID)
		return e
	})
}

// OpenTaskRun binds every model/tool claim and receipt transaction to the
// current task lease. A stale worker cannot commit or start another step.
func (s *Store) OpenTaskRun(ctx context.Context, l Lease, o Options) (*Run, error) {
	r := &Run{s: s, id: l.TaskID, opts: o, lease: &l}
	err := r.transaction(ctx, func(tx *sql.Tx) error {
		var parent string
		if e := tx.QueryRowContext(ctx, s.q("SELECT parent_id FROM gopi_runs WHERE id=?"), l.TaskID).Scan(&parent); e != nil {
			return e
		}
		if parent != o.ParentID {
			return ErrChanged
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return r, nil
}
func (s *Store) ensureSettled(ctx context.Context, tx *sql.Tx, id string, requireAll bool) error {
	var n int
	clause := "state='started'"
	if requireAll {
		clause = "state<>'done'"
	}
	q := "SELECT (SELECT count(*) FROM gopi_model_steps WHERE run_id=? AND state<>'done')+(SELECT count(*) FROM gopi_tools WHERE run_id=? AND " + clause + ")"
	if e := tx.QueryRowContext(ctx, s.q(q), id, id).Scan(&n); e != nil {
		return e
	}
	if n != 0 {
		return ErrUnknown
	}
	return nil
}

// FinishTask commits result and terminal event together. Unknown external
// effects cannot be hidden behind a successful, failed or cancelled terminal.
func (s *Store) FinishTask(ctx context.Context, l Lease, state TaskState, result json.RawMessage) error {
	if state != Blocked && !state.Terminal() {
		return ErrTaskState
	}
	if len(result) == 0 {
		result = json.RawMessage("null")
	}
	if !json.Valid(result) {
		return ErrChanged
	}
	return s.taskTx(ctx, func(tx *sql.Tx) error {
		if e := s.fence(ctx, tx, l); e != nil {
			return e
		}
		if state == Succeeded {
			if e := s.checkCancellation(ctx, tx, l.TaskID); e != nil {
				return e
			}
		}
		if state != Blocked {
			if e := s.ensureSettled(ctx, tx, l.TaskID, state == Succeeded); e != nil {
				return e
			}
		}
		now, e := s.now(ctx, tx)
		if e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, s.q("UPDATE gopi_tasks SET state=?,result=?,worker='',lease_until=0,wake_at=0,wait_name='',updated=? WHERE id=?"), state, string(result), now, l.TaskID)
		if e != nil {
			return e
		}
		if _, e = s.addTaskEvent(ctx, tx, l.TaskID, "finished", state, now); e != nil {
			return e
		}
		if state.Terminal() {
			if e = s.finishConversationTurn(ctx, tx, l.TaskID, state, result); e != nil {
				return e
			}
			return s.wakeParent(ctx, tx, l.TaskID, now)
		}
		return nil
	})
}

// ResumeTask explicitly makes a blocked run eligible for reconciliation.
// Existing started steps remain started, so the checkpoint owner cannot
// blindly repeat the original external request.
func (s *Store) ResumeTask(ctx context.Context, id string) error {
	return s.taskTx(ctx, func(tx *sql.Tx) error {
		now, e := s.now(ctx, tx)
		if e != nil {
			return e
		}
		res, e := tx.ExecContext(ctx, s.q("UPDATE gopi_tasks SET state='queued',result='',updated=? WHERE id=? AND state='blocked'"), now, id)
		if e != nil {
			return e
		}
		n, e := res.RowsAffected()
		if e != nil {
			return e
		}
		if n != 1 {
			return ErrTaskState
		}
		_, e = s.addTaskEvent(ctx, tx, id, "resumed", Queued, now)
		return e
	})
}

// SleepTask suspends until a stable absolute deadline. Return true when the
// deadline has elapsed; otherwise the caller must yield the current lease.
func (s *Store) SleepTask(ctx context.Context, l Lease, until time.Time) (bool, error) {
	elapsed := false
	err := s.taskTx(ctx, func(tx *sql.Tx) error {
		if e := s.fence(ctx, tx, l); e != nil {
			return e
		}
		if e := s.checkCancellation(ctx, tx, l.TaskID); e != nil {
			return e
		}
		if e := s.ensureSettled(ctx, tx, l.TaskID, false); e != nil {
			return e
		}
		now, e := s.now(ctx, tx)
		if e != nil {
			return e
		}
		if until.UnixMilli() <= now {
			elapsed = true
			return nil
		}
		_, e = tx.ExecContext(ctx, s.q("UPDATE gopi_tasks SET state='sleeping',wake_at=?,worker='',lease_until=0,updated=? WHERE id=?"), until.UnixMilli(), now, l.TaskID)
		if e != nil {
			return e
		}
		_, e = s.addTaskEvent(ctx, tx, l.TaskID, "sleeping", Sleeping, now)
		return e
	})
	return elapsed, err
}
func (s *Store) SignalTask(ctx context.Context, id, signalID, name string, payload json.RawMessage) error {
	if id == "" || signalID == "" || name == "" || strings.HasPrefix(name, childWaitPrefix) || !json.Valid(payload) {
		return ErrChanged
	}
	return s.taskTx(ctx, func(tx *sql.Tx) error {
		// All task state mutations and inbox writes serialize on the same row.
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
		var oldName, oldPayload string
		e = tx.QueryRowContext(ctx, s.q("SELECT name,payload FROM gopi_task_signals WHERE task_id=? AND id=?"), id, signalID).Scan(&oldName, &oldPayload)
		if e == nil {
			if oldName != name || oldPayload != string(payload) {
				return ErrChanged
			}
			return nil
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		var state TaskState
		var waitName string
		if e = tx.QueryRowContext(ctx, s.q("SELECT state,wait_name FROM gopi_tasks WHERE id=?"), id).Scan(&state, &waitName); e != nil {
			return e
		}
		if state.Terminal() {
			return ErrTaskState
		}
		now, e := s.now(ctx, tx)
		if e != nil {
			return e
		}
		if state == Waiting && waitName == name {
			state = Queued
			if _, e = tx.ExecContext(ctx, s.q("UPDATE gopi_tasks SET state='queued',wait_name='',updated=? WHERE id=?"), now, id); e != nil {
				return e
			}
		}
		seq, e := s.addTaskEvent(ctx, tx, id, "signal", state, now)
		if e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, s.q("INSERT INTO gopi_task_signals(task_id,id,name,payload,seq) VALUES(?,?,?,?,?)"), id, signalID, name, string(payload), seq)
		return e
	})
}

// ReceiveSignal uses a stable read key so replay returns the same consumed
// signal. If none exists, atomically suspend without a lost-wakeup window.
func (s *Store) ReceiveSignal(ctx context.Context, l Lease, readKey, name string) (payload json.RawMessage, ready bool, err error) {
	if readKey == "" || name == "" || strings.HasPrefix(name, childWaitPrefix) {
		return nil, false, ErrChanged
	}
	err = s.taskTx(ctx, func(tx *sql.Tx) error {
		if e := s.fence(ctx, tx, l); e != nil {
			return e
		}
		if e := s.checkCancellation(ctx, tx, l.TaskID); e != nil {
			return e
		}
		var oldName, raw, id string
		e := tx.QueryRowContext(ctx, s.q("SELECT name,payload FROM gopi_task_signals WHERE task_id=? AND consumed_by=?"), l.TaskID, readKey).Scan(&oldName, &raw)
		if e == nil {
			if oldName != name {
				return ErrChanged
			}
			payload = json.RawMessage(raw)
			ready = true
			return nil
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		e = tx.QueryRowContext(ctx, s.q("SELECT id,payload FROM gopi_task_signals WHERE task_id=? AND name=? AND consumed_by='' ORDER BY seq LIMIT 1"), l.TaskID, name).Scan(&id, &raw)
		if e == nil {
			if _, e = tx.ExecContext(ctx, s.q("UPDATE gopi_task_signals SET consumed_by=? WHERE task_id=? AND id=?"), readKey, l.TaskID, id); e != nil {
				return e
			}
			payload = json.RawMessage(raw)
			ready = true
			return nil
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		if e = s.ensureSettled(ctx, tx, l.TaskID, false); e != nil {
			return e
		}
		now, e := s.now(ctx, tx)
		if e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, s.q("UPDATE gopi_tasks SET state='waiting',wait_name=?,worker='',lease_until=0,updated=? WHERE id=?"), name, now, l.TaskID)
		if e != nil {
			return e
		}
		_, e = s.addTaskEvent(ctx, tx, l.TaskID, "waiting", Waiting, now)
		return e
	})
	if err != nil {
		return nil, false, err
	}
	return payload, ready, nil
}

// CancelTask cancels only a suspended or queued task with no unresolved
// effects. Running tasks require cooperative cancellation by their owner.
func (s *Store) CancelTask(ctx context.Context, id string) error {
	return s.taskTx(ctx, func(tx *sql.Tx) error {
		now, e := s.now(ctx, tx)
		if e != nil {
			return e
		}
		res, e := tx.ExecContext(ctx, s.q("UPDATE gopi_tasks SET state='cancelled',worker='',lease_until=0,wake_at=0,wait_name='',updated=? WHERE id=? AND state IN ('queued','waiting','sleeping','blocked')"), now, id)
		if e != nil {
			return e
		}
		n, e := res.RowsAffected()
		if e != nil {
			return e
		}
		if n != 1 {
			return ErrTaskState
		}
		if e = s.ensureSettled(ctx, tx, id, false); e != nil {
			return e
		}
		if _, e = s.addTaskEvent(ctx, tx, id, "cancelled", Cancelled, now); e != nil {
			return e
		}
		if e = s.finishConversationTurn(ctx, tx, id, Cancelled, nil); e != nil {
			return e
		}
		return s.wakeParent(ctx, tx, id, now)
	})
}
func (s *Store) TaskEvents(ctx context.Context, id string, after int64, limit int) ([]TaskEvent, error) {
	if after < 0 || limit <= 0 || limit > 1000 {
		return nil, fmt.Errorf("invalid task event cursor")
	}
	rows, err := s.db.QueryContext(ctx, s.q("SELECT seq,kind,state,at_ms FROM gopi_task_events WHERE task_id=? AND seq>? ORDER BY seq LIMIT ?"), id, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TaskEvent
	for rows.Next() {
		var e TaskEvent
		if err = rows.Scan(&e.Sequence, &e.Kind, &e.State, &e.AtMS); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

const childWaitPrefix = "@child:"

// WaitChild returns a completed child or atomically suspends the parent.
// A child completion/cancellation wakes only its own waiting parent.
func (s *Store) WaitChild(ctx context.Context, l Lease, childID string) (child Task, ready bool, err error) {
	if childID == "" || childID == l.TaskID {
		return child, false, ErrChanged
	}
	err = s.taskTx(ctx, func(tx *sql.Tx) error {
		if e := s.fence(ctx, tx, l); e != nil {
			return e
		}
		if e := s.checkCancellation(ctx, tx, l.TaskID); e != nil {
			return e
		}
		var e error
		child, e = scanTask(tx.QueryRowContext(ctx, s.q("SELECT "+taskFields+" FROM gopi_tasks WHERE id=? AND parent_id=?"), childID, l.TaskID))
		if e != nil {
			return e
		}
		if child.State.Terminal() {
			ready = true
			return nil
		}
		if e = s.ensureSettled(ctx, tx, l.TaskID, false); e != nil {
			return e
		}
		now, e := s.now(ctx, tx)
		if e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, s.q("UPDATE gopi_tasks SET state='waiting',wait_name=?,worker='',lease_until=0,updated=? WHERE id=?"), childWaitPrefix+childID, now, l.TaskID)
		if e != nil {
			return e
		}
		_, e = s.addTaskEvent(ctx, tx, l.TaskID, "waiting_child", Waiting, now)
		return e
	})
	if err != nil {
		return Task{}, false, err
	}
	return child, ready, nil
}
func (s *Store) wakeParent(ctx context.Context, tx *sql.Tx, childID string, now int64) error {
	var parent string
	if e := tx.QueryRowContext(ctx, s.q("SELECT parent_id FROM gopi_tasks WHERE id=?"), childID).Scan(&parent); e != nil {
		return e
	}
	if parent == "" {
		return nil
	}
	// Lock the parent even if its current committed state is running. Otherwise
	// a concurrent WaitChild could suspend after this update and miss the wakeup.
	if _, e := tx.ExecContext(ctx, s.q("UPDATE gopi_tasks SET epoch=epoch WHERE id=?"), parent); e != nil {
		return e
	}
	res, e := tx.ExecContext(ctx, s.q("UPDATE gopi_tasks SET state='queued',wait_name='',updated=? WHERE id=? AND state='waiting' AND wait_name=?"), now, parent, childWaitPrefix+childID)
	if e != nil {
		return e
	}
	n, e := res.RowsAffected()
	if e != nil {
		return e
	}
	if n == 1 {
		_, e = s.addTaskEvent(ctx, tx, parent, "child_finished", Queued, now)
	}
	return e
}
