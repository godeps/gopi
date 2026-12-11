// Package durable provides a database-backed GoPi checkpoint owner. Model and
// tool dispatch are claimed in SQL before I/O. Ambiguous outcomes require
// reconciliation; a process restart never blindly repeats a claimed effect.
package durable

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/godeps/gopi"
)

var (
	ErrUnknown = errors.New("gopi: outcome requires reconciliation")
	ErrChanged = errors.New("gopi: run binding or checkpoint input changed")
	ErrOrder   = errors.New("gopi: earlier checkpoint is incomplete")
)

type Store struct {
	db       *sql.DB
	postgres bool
}
type ToolRef struct {
	RunID       string
	Step, Index int
	OperationID string
}
type Executor func(context.Context, ToolRef, gopi.ToolIntent) (gopi.ToolResult, error)
type ToolReconciler func(context.Context, ToolRef, gopi.ToolIntent) (gopi.ToolResult, bool, error)
type ModelReconciler func(context.Context, string, int, json.RawMessage) (gopi.ModelStep, bool, error)
type Options struct {
	// Binding is an opaque immutable model/account/input binding. Do not store
	// secrets here. Namespace the RunID by tenant when operating a shared DB.
	Binding        string
	ParentID       string
	Execute        Executor
	ReconcileTool  ToolReconciler
	ReconcileModel ModelReconciler
	// ParallelRead is an explicit host classification of a tool intent as
	// side-effect-free and independent of every other call in its batch.
	// The executor must still authorize each invocation.
	ParallelRead func(context.Context, ToolRef, gopi.ToolIntent) (bool, error)
	MaxParallel  int
	Delegation   *DelegationPolicy
}
type Run struct {
	s     *Store
	id    string
	opts  Options
	lease *Lease
}

const schema = `
CREATE TABLE IF NOT EXISTS gopi_runs(id TEXT PRIMARY KEY,binding TEXT NOT NULL,parent_id TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS gopi_model_steps(run_id TEXT NOT NULL,step INTEGER NOT NULL,request TEXT NOT NULL,state TEXT NOT NULL,response TEXT NOT NULL DEFAULT '',PRIMARY KEY(run_id,step));
CREATE TABLE IF NOT EXISTS gopi_tools(run_id TEXT NOT NULL,step INTEGER NOT NULL,position INTEGER NOT NULL,operation_id TEXT NOT NULL UNIQUE,intent TEXT NOT NULL,state TEXT NOT NULL,result TEXT NOT NULL DEFAULT '',PRIMARY KEY(run_id,step,position));
CREATE TABLE IF NOT EXISTS gopi_steering(run_id TEXT NOT NULL,id TEXT NOT NULL,message TEXT NOT NULL,step INTEGER NOT NULL DEFAULT -1,PRIMARY KEY(run_id,id));
CREATE TABLE IF NOT EXISTS gopi_steering_steps(run_id TEXT NOT NULL,step INTEGER NOT NULL,messages TEXT NOT NULL,PRIMARY KEY(run_id,step));
`

func New(ctx context.Context, db *sql.DB, dialect string) (*Store, error) {
	if db == nil || (dialect != "sqlite" && dialect != "postgres") {
		return nil, errors.New("gopi: SQL database and sqlite/postgres dialect required")
	}
	s := &Store{db: db, postgres: dialect == "postgres"}
	// Schema installation is atomic. PostgreSQL's IF NOT EXISTS alone
	// cannot prevent concurrent first-start catalog races.
	if err := s.taskTx(ctx, func(tx *sql.Tx) error {
		if s.postgres {
			if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(5138239376541201001)"); err != nil {
				return err
			}
		}
		for _, stmt := range strings.Split(schema+taskSchema+conversationSchema+contextSchema+cancelSchema+compactionSchema+billingSchema+importSchema, ";") {
			if strings.TrimSpace(stmt) != "" {
				if _, err := tx.ExecContext(ctx, stmt); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return s, nil
}
func (s *Store) q(q string) string {
	if !s.postgres {
		return q
	}
	var b strings.Builder
	n := 0
	for _, r := range q {
		if r == '?' {
			n++
			fmt.Fprintf(&b, "$%d", n)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}
func (s *Store) Open(ctx context.Context, id string, o Options) (*Run, error) {
	if id == "" || o.Binding == "" || o.ParentID == id {
		return nil, ErrChanged
	}
	if o.ParentID != "" {
		var parent string
		if err := s.db.QueryRowContext(ctx, s.q("SELECT id FROM gopi_runs WHERE id=?"), o.ParentID).Scan(&parent); err != nil {
			return nil, err
		}
	}
	if strings.HasPrefix(id, "conversation:") || strings.HasPrefix(id, "child:") {
		var n int
		if err := s.db.QueryRowContext(ctx, s.q("SELECT count(*) FROM gopi_tasks WHERE id=?"), id).Scan(&n); err != nil {
			return nil, err
		}
		if n != 0 {
			return nil, ErrTaskLeaseRequired
		}
		return nil, ErrChanged
	}
	if _, err := s.db.ExecContext(ctx, s.q("INSERT INTO gopi_runs(id,binding,parent_id) VALUES(?,?,?) ON CONFLICT(id) DO NOTHING"), id, o.Binding, o.ParentID); err != nil {
		return nil, err
	}
	var b, p string
	if err := s.db.QueryRowContext(ctx, s.q("SELECT binding,parent_id FROM gopi_runs WHERE id=?"), id).Scan(&b, &p); err != nil {
		return nil, err
	}
	if b != o.Binding || p != o.ParentID {
		return nil, ErrChanged
	}
	var taskCount int
	if err := s.db.QueryRowContext(ctx, s.q("SELECT count(*) FROM gopi_tasks WHERE id=?"), id).Scan(&taskCount); err != nil {
		return nil, err
	}
	if taskCount != 0 {
		return nil, ErrTaskLeaseRequired
	}
	return &Run{s: s, id: id, opts: o}, nil
}
func (r *Run) transaction(ctx context.Context, f func(*sql.Tx) error) error {
	tx, err := r.s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if r.lease != nil {
		if err = r.s.fence(ctx, tx, *r.lease); err != nil {
			return err
		}
	}
	// Serialize run-local state changes, including steering assignment. On
	// SQLite this obtains the write lock; on PostgreSQL it locks the run row.
	result, err := tx.ExecContext(ctx, r.s.q("UPDATE gopi_runs SET binding=binding WHERE id=? AND binding=?"), r.id, r.opts.Binding)
	if err != nil {
		return err
	}
	if n, e := result.RowsAffected(); e != nil || n != 1 {
		return ErrChanged
	}
	if r.lease == nil {
		var n int
		if err = tx.QueryRowContext(ctx, r.s.q("SELECT count(*) FROM gopi_tasks WHERE id=?"), r.id).Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			return ErrTaskLeaseRequired
		}
	}
	if err = f(tx); err != nil {
		return err
	}
	return tx.Commit()
}
func (r *Run) Model(ctx context.Context, step int, request json.RawMessage, generate func(context.Context) (gopi.ModelStep, error)) (gopi.ModelStep, error) {
	var out gopi.ModelStep
	if step < 0 || !json.Valid(request) || generate == nil {
		return out, ErrChanged
	}
	var state, stored, response string
	claimed := false
	err := r.transaction(ctx, func(tx *sql.Tx) error {
		e := tx.QueryRowContext(ctx, r.s.q("SELECT state,request,response FROM gopi_model_steps WHERE run_id=? AND step=?"), r.id, step).Scan(&state, &stored, &response)
		if e == nil {
			if stored != string(request) {
				return ErrChanged
			}
			return nil
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		if e = r.checkCancellation(ctx, tx); e != nil {
			return e
		}
		var n, pending int
		if e = tx.QueryRowContext(ctx, r.s.q("SELECT count(*) FROM gopi_model_steps WHERE run_id=? AND step<? AND state='done'"), r.id, step).Scan(&n); e != nil {
			return e
		}
		if e = tx.QueryRowContext(ctx, r.s.q("SELECT count(*) FROM gopi_tools WHERE run_id=? AND step<? AND state<>'done'"), r.id, step).Scan(&pending); e != nil {
			return e
		}
		if n != step || pending != 0 {
			return ErrOrder
		}
		_, e = tx.ExecContext(ctx, r.s.q("INSERT INTO gopi_model_steps(run_id,step,request,state) VALUES(?,?,?,'started')"), r.id, step, string(request))
		claimed = e == nil
		return e
	})
	if err != nil {
		return out, err
	}
	if state == "done" {
		err = json.Unmarshal([]byte(response), &out)
		return out, err
	}
	if claimed {
		out, err = generate(ctx)
	} else if r.opts.ReconcileModel != nil {
		var found bool
		out, found, err = r.opts.ReconcileModel(ctx, r.id, step, request)
		if err == nil && !found {
			err = ErrUnknown
		}
	} else {
		return out, ErrUnknown
	}
	if err != nil {
		return gopi.ModelStep{}, errors.Join(ErrUnknown, err)
	}
	if err = r.commitModel(ctx, step, out); err != nil {
		return gopi.ModelStep{}, errors.Join(ErrUnknown, err)
	}
	return out, nil
}
func (r *Run) ref(step, index int) ToolRef {
	raw, _ := json.Marshal([]any{r.id, step, index})
	sum := sha256.Sum256(raw)
	return ToolRef{RunID: r.id, Step: step, Index: index, OperationID: hex.EncodeToString(sum[:])}
}
func (r *Run) commitModel(ctx context.Context, step int, m gopi.ModelStep) error {
	if err := m.Validate(); err != nil {
		return errors.Join(ErrChanged, err)
	}
	encoded, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return r.transaction(ctx, func(tx *sql.Tx) error {
		var state, prior string
		if e := tx.QueryRowContext(ctx, r.s.q("SELECT state,response FROM gopi_model_steps WHERE run_id=? AND step=?"), r.id, step).Scan(&state, &prior); e != nil {
			return e
		}
		if state == "done" {
			if prior != string(encoded) {
				return ErrChanged
			}
			return nil
		}
		if state != "started" {
			return ErrChanged
		}
		for i, in := range m.Tools {
			raw, e := json.Marshal(in)
			if e != nil {
				return e
			}
			if _, e = tx.ExecContext(ctx, r.s.q("INSERT INTO gopi_tools(run_id,step,position,operation_id,intent,state) VALUES(?,?,?,?,?,'pending')"), r.id, step, i, r.ref(step, i).OperationID, string(raw)); e != nil {
				return e
			}
		}
		_, e := tx.ExecContext(ctx, r.s.q("UPDATE gopi_model_steps SET state='done',response=? WHERE run_id=? AND step=? AND state='started'"), string(encoded), r.id, step)
		return e
	})
}
func (r *Run) Tool(ctx context.Context, step, index int) (gopi.ToolResult, error) {
	return r.tool(ctx, step, index, false)
}

func (r *Run) tool(ctx context.Context, step, index int, parallel bool) (gopi.ToolResult, error) {
	var result gopi.ToolResult
	var in gopi.ToolIntent
	var state, raw, saved, operationID, modelRaw string
	claimed := false
	delegate := false
	if step < 0 || index < 0 {
		return result, ErrChanged
	}
	err := r.transaction(ctx, func(tx *sql.Tx) error {
		if e := tx.QueryRowContext(ctx, r.s.q("SELECT t.state,t.intent,t.result,t.operation_id,m.response FROM gopi_tools t JOIN gopi_model_steps m ON m.run_id=t.run_id AND m.step=t.step AND m.state='done' WHERE t.run_id=? AND t.step=? AND t.position=?"), r.id, step, index).Scan(&state, &raw, &saved, &operationID, &modelRaw); e != nil {
			return e
		}
		if e := json.Unmarshal([]byte(raw), &in); e != nil {
			return e
		}
		var model gopi.ModelStep
		if json.Unmarshal([]byte(modelRaw), &model) != nil || model.Validate() != nil || index >= len(model.Tools) || operationID != r.ref(step, index).OperationID {
			return ErrChanged
		}
		expected, e := json.Marshal(model.Tools[index])
		if e != nil {
			return e
		}
		actual, e := json.Marshal(in)
		if e != nil {
			return e
		}
		if string(expected) != string(actual) {
			return ErrChanged
		}
		if state != "pending" {
			return nil
		}
		if e = r.checkCancellation(ctx, tx); e != nil {
			return e
		}
		var pending int
		order := "SELECT count(*) FROM gopi_tools WHERE run_id=? AND (step<? OR (step=? AND position<?)) AND state<>'done'"
		args := []any{r.id, step, step, index}
		if parallel {
			order = "SELECT count(*) FROM gopi_tools WHERE run_id=? AND step<? AND state<>'done'"
			args = []any{r.id, step}
		}
		if e := tx.QueryRowContext(ctx, r.s.q(order), args...).Scan(&pending); e != nil {
			return e
		}
		if pending != 0 {
			return ErrOrder
		}
		if r.opts.Delegation != nil && isDelegation(in.Name) {
			if parallel {
				return ErrChanged
			}
			delegate = true
			return nil
		}
		if r.opts.Execute == nil {
			return errors.New("gopi: no authorized executor")
		}
		_, e = tx.ExecContext(ctx, r.s.q("UPDATE gopi_tools SET state='started' WHERE run_id=? AND step=? AND position=? AND state='pending'"), r.id, step, index)
		claimed = e == nil
		return e
	})
	if err != nil {
		return result, err
	}
	if state == "done" {
		err = json.Unmarshal([]byte(saved), &result)
		return result, err
	}
	if delegate {
		return r.delegation(ctx, step, index, in)
	}
	ref := r.ref(step, index)
	if claimed {
		result, err = r.opts.Execute(ctx, ref, in)
	} else if r.opts.ReconcileTool != nil {
		var found bool
		result, found, err = r.opts.ReconcileTool(ctx, ref, in)
		if err == nil && !found {
			err = ErrUnknown
		}
	} else {
		return result, ErrUnknown
	}
	if err != nil {
		return gopi.ToolResult{}, errors.Join(ErrUnknown, err)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return gopi.ToolResult{}, err
	}
	err = r.transaction(ctx, func(tx *sql.Tx) error {
		var state, prior string
		if e := tx.QueryRowContext(ctx, r.s.q("SELECT state,result FROM gopi_tools WHERE run_id=? AND step=? AND position=?"), r.id, step, index).Scan(&state, &prior); e != nil {
			return e
		}
		if state == "done" {
			if prior != string(encoded) {
				return ErrChanged
			}
			return nil
		}
		if state != "started" {
			return ErrChanged
		}
		_, e := tx.ExecContext(ctx, r.s.q("UPDATE gopi_tools SET state='done',result=? WHERE run_id=? AND step=? AND position=? AND state='started'"), string(encoded), r.id, step, index)
		return e
	})
	if err != nil {
		return gopi.ToolResult{}, errors.Join(ErrUnknown, err)
	}
	return result, nil
}

// EnqueueSteering is idempotent for a stable caller-supplied ID; it cannot
// change an already-bound step. Use lexically sortable IDs to preserve order.
func (r *Run) EnqueueSteering(ctx context.Context, id, message string) error {
	if id == "" || strings.TrimSpace(message) == "" {
		return ErrChanged
	}
	return r.transaction(ctx, func(tx *sql.Tx) error {
		if _, e := tx.ExecContext(ctx, r.s.q("INSERT INTO gopi_steering(run_id,id,message) VALUES(?,?,?) ON CONFLICT(run_id,id) DO NOTHING"), r.id, id, message); e != nil {
			return e
		}
		var got string
		if e := tx.QueryRowContext(ctx, r.s.q("SELECT message FROM gopi_steering WHERE run_id=? AND id=?"), r.id, id).Scan(&got); e != nil {
			return e
		}
		if got != message {
			return ErrChanged
		}
		return nil
	})
}
func (r *Run) Steering(ctx context.Context, step int) ([]string, error) {
	if step <= 0 {
		return nil, ErrChanged
	}
	var messages []string
	err := r.transaction(ctx, func(tx *sql.Tx) error {
		var raw string
		e := tx.QueryRowContext(ctx, r.s.q("SELECT messages FROM gopi_steering_steps WHERE run_id=? AND step=?"), r.id, step).Scan(&raw)
		if e == nil {
			return json.Unmarshal([]byte(raw), &messages)
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		rows, e := tx.QueryContext(ctx, r.s.q("SELECT message FROM gopi_steering WHERE run_id=? AND step=-1 ORDER BY id"), r.id)
		if e != nil {
			return e
		}
		for rows.Next() {
			var m string
			if e = rows.Scan(&m); e != nil {
				rows.Close()
				return e
			}
			messages = append(messages, m)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return e
		}
		b, e := json.Marshal(messages)
		if e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, r.s.q("INSERT INTO gopi_steering_steps(run_id,step,messages) VALUES(?,?,?)"), r.id, step, string(b)); e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, r.s.q("UPDATE gopi_steering SET step=? WHERE run_id=? AND step=-1"), step, r.id)
		return e
	})
	return messages, err
}

var _ gopi.Checkpoints = (*Run)(nil)
var _ gopi.SteeringProvider = (*Run)(nil)
