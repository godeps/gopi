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

const conversationSchema = `
CREATE TABLE IF NOT EXISTS gopi_conversations(id TEXT PRIMARY KEY,binding TEXT NOT NULL,version TEXT NOT NULL,initial_request TEXT NOT NULL,context_request TEXT NOT NULL,next_seq BIGINT NOT NULL DEFAULT 0,active_task TEXT NOT NULL DEFAULT '',paused INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS gopi_conversation_turns(conversation_id TEXT NOT NULL,input_id TEXT NOT NULL,seq BIGINT NOT NULL,task_id TEXT NOT NULL UNIQUE,message TEXT NOT NULL,state TEXT NOT NULL,PRIMARY KEY(conversation_id,input_id),UNIQUE(conversation_id,seq));
CREATE INDEX IF NOT EXISTS gopi_conversation_pending ON gopi_conversation_turns(conversation_id,state,seq);
`

const ConversationPending = "pending"

type ConversationSpec struct {
	ID, Binding, Version string
	Initial              gopi.Request
}
type Conversation struct {
	ID, Binding, Version, ActiveTask string
	Paused                           bool
	NextSequence, Revision           int64
	Context                          gopi.Request
}
type ConversationTurn struct {
	ConversationID, InputID, TaskID string
	Sequence                        int64
	Message                         gopi.Message
	// pending is an accepted inbox item not yet materialized as a task.
	// After admission, active/terminal status is obtained from the task.
	State string
}

func scanConversation(r rowScanner) (Conversation, error) {
	var c Conversation
	var raw string
	var paused int
	err := r.Scan(&c.ID, &c.Binding, &c.Version, &c.ActiveTask, &paused, &c.NextSequence, &raw, &c.Revision)
	if err != nil {
		return c, err
	}
	c.Paused = paused != 0
	err = json.Unmarshal([]byte(raw), &c.Context)
	return c, err
}

const conversationFields = "id,binding,version,active_task,paused,next_seq,context_request,COALESCE((SELECT MAX(revision) FROM gopi_context_changes WHERE conversation_id=gopi_conversations.id),0)"

func (s *Store) CreateConversation(ctx context.Context, spec ConversationSpec) (Conversation, error) {
	if strings.TrimSpace(spec.ID) == "" || spec.Binding == "" || spec.Version == "" {
		return Conversation{}, ErrChanged
	}
	raw, err := json.Marshal(spec.Initial)
	if err != nil {
		return Conversation{}, err
	}
	var out Conversation
	err = s.taskTx(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, s.q("INSERT INTO gopi_conversations(id,binding,version,initial_request,context_request) VALUES(?,?,?,?,?) ON CONFLICT(id) DO NOTHING"), spec.ID, spec.Binding, spec.Version, string(raw), string(raw))
		if e != nil {
			return e
		}
		var binding, version, initial string
		e = tx.QueryRowContext(ctx, s.q("SELECT COALESCE((SELECT old_binding FROM gopi_context_changes WHERE conversation_id=gopi_conversations.id ORDER BY revision LIMIT 1),binding),COALESCE((SELECT old_version FROM gopi_context_changes WHERE conversation_id=gopi_conversations.id ORDER BY revision LIMIT 1),version),initial_request FROM gopi_conversations WHERE id=?"), spec.ID).Scan(&binding, &version, &initial)
		if e != nil {
			return e
		}
		if binding != spec.Binding || version != spec.Version || initial != string(raw) {
			return ErrChanged
		}
		out, e = scanConversation(tx.QueryRowContext(ctx, s.q("SELECT "+conversationFields+" FROM gopi_conversations WHERE id=?"), spec.ID))
		return e
	})
	if err != nil {
		return Conversation{}, err
	}
	return out, nil
}
func (s *Store) GetConversation(ctx context.Context, id string) (Conversation, error) {
	return scanConversation(s.db.QueryRowContext(ctx, s.q("SELECT "+conversationFields+" FROM gopi_conversations WHERE id=?"), id))
}
func (s *Store) lockConversation(ctx context.Context, tx *sql.Tx, id string) (Conversation, error) {
	res, err := tx.ExecContext(ctx, s.q("UPDATE gopi_conversations SET next_seq=next_seq WHERE id=?"), id)
	if err != nil {
		return Conversation{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Conversation{}, err
	}
	if n != 1 {
		return Conversation{}, sql.ErrNoRows
	}
	return scanConversation(tx.QueryRowContext(ctx, s.q("SELECT "+conversationFields+" FROM gopi_conversations WHERE id=?"), id))
}
func scanConversationTurn(r rowScanner) (ConversationTurn, error) {
	var t ConversationTurn
	var raw string
	err := r.Scan(&t.ConversationID, &t.InputID, &t.Sequence, &t.TaskID, &raw, &t.State)
	if err != nil {
		return t, err
	}
	err = json.Unmarshal([]byte(raw), &t.Message)
	return t, err
}

const conversationTurnFields = "conversation_id,input_id,seq,task_id,message,state"

func conversationTaskID(id, input string) string {
	raw, _ := json.Marshal([]string{id, input})
	sum := sha256.Sum256(raw)
	return "conversation:" + hex.EncodeToString(sum[:])
}

// EnqueueConversation accepts a user message exactly once per input ID. A
// conversation has at most one materialized task. Its next request is built
// only after its predecessor commits, using the current committed context.
func (s *Store) EnqueueConversation(ctx context.Context, id, inputID string, message gopi.Message) (ConversationTurn, error) {
	if id == "" || strings.TrimSpace(inputID) == "" || message.Role != gopi.RoleUser || (strings.TrimSpace(message.Content) == "" && len(message.Images) == 0) || len(message.ToolCalls) > 0 || message.ToolCallID != "" || message.ProviderState != nil || message.ReasoningContent != "" || message.Usage.ContextTokens() != 0 {
		return ConversationTurn{}, ErrChanged
	}
	raw, err := json.Marshal(message)
	if err != nil {
		return ConversationTurn{}, err
	}
	var out ConversationTurn
	err = s.taskTx(ctx, func(tx *sql.Tx) error {
		c, e := s.lockConversation(ctx, tx, id)
		if e != nil {
			return e
		}
		var prior string
		e = tx.QueryRowContext(ctx, s.q("SELECT message FROM gopi_conversation_turns WHERE conversation_id=? AND input_id=?"), id, inputID).Scan(&prior)
		if e == nil {
			if prior != string(raw) {
				return ErrChanged
			}
		} else if errors.Is(e, sql.ErrNoRows) {
			seq := c.NextSequence + 1
			_, e = tx.ExecContext(ctx, s.q("UPDATE gopi_conversations SET next_seq=? WHERE id=?"), seq, id)
			if e != nil {
				return e
			}
			_, e = tx.ExecContext(ctx, s.q("INSERT INTO gopi_conversation_turns(conversation_id,input_id,seq,task_id,message,state) VALUES(?,?,?,?,?,'pending')"), id, inputID, seq, conversationTaskID(id, inputID), string(raw))
			if e != nil {
				return e
			}
			if e = s.promoteConversation(ctx, tx, c); e != nil {
				return e
			}
		} else {
			return e
		}
		out, e = s.readConversationTurn(ctx, tx, id, inputID)
		return e
	})
	if err != nil {
		return ConversationTurn{}, err
	}
	return out, nil
}

func (s *Store) readConversationTurn(ctx context.Context, tx *sql.Tx, id, inputID string) (ConversationTurn, error) {
	q := "SELECT t.conversation_id,t.input_id,t.seq,t.task_id,t.message,COALESCE(j.state,t.state) FROM gopi_conversation_turns t LEFT JOIN gopi_tasks j ON j.id=t.task_id WHERE t.conversation_id=? AND t.input_id=?"
	return scanConversationTurn(tx.QueryRowContext(ctx, s.q(q), id, inputID))
}
func (s *Store) ConversationTurns(ctx context.Context, id string, after int64, limit int) ([]ConversationTurn, error) {
	if after < 0 || limit <= 0 || limit > 1000 {
		return nil, ErrChanged
	}
	q := "SELECT t.conversation_id,t.input_id,t.seq,t.task_id,t.message,COALESCE(j.state,t.state) FROM gopi_conversation_turns t LEFT JOIN gopi_tasks j ON j.id=t.task_id WHERE t.conversation_id=? AND t.seq>? ORDER BY t.seq LIMIT ?"
	rows, err := s.db.QueryContext(ctx, s.q(q), id, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ConversationTurn
	for rows.Next() {
		t, e := scanConversationTurn(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// promoteConversation requires the conversation row lock. It never locks an
// existing active task, avoiding inversion with FinishTask's task->session
// lock order. A new task and its immutable request are inserted atomically.
func (s *Store) promoteConversation(ctx context.Context, tx *sql.Tx, c Conversation) error {
	if c.Paused || c.ActiveTask != "" {
		return nil
	}
	t, e := scanConversationTurn(tx.QueryRowContext(ctx, s.q("SELECT "+conversationTurnFields+" FROM gopi_conversation_turns WHERE conversation_id=? AND state='pending' ORDER BY seq LIMIT 1"), c.ID))
	if errors.Is(e, sql.ErrNoRows) {
		return nil
	}
	if e != nil {
		return e
	}
	req := c.Context
	req.History = append(req.History, t.Message)
	raw, e := json.Marshal(req)
	if e != nil {
		return e
	}
	// The ID is derived from the durable inbox item, not supplied by a model.
	var out Task
	if e = s.submitTask(ctx, tx, TaskSpec{ID: t.TaskID, Binding: c.Binding, Version: c.Version, Request: raw}, &out); e != nil {
		return e
	}
	if out.State != Queued || out.Epoch != 0 {
		return ErrChanged
	}
	if _, e = tx.ExecContext(ctx, s.q("UPDATE gopi_conversation_turns SET state='admitted' WHERE task_id=? AND state='pending'"), t.TaskID); e != nil {
		return e
	}
	_, e = tx.ExecContext(ctx, s.q("UPDATE gopi_conversations SET active_task=? WHERE id=?"), t.TaskID, c.ID)
	return e
}

// ResumeConversation explicitly continues after a failed or cancelled turn.
// Successful history remains authoritative. The host must reconcile any known
// effects of the failed turn before it decides to continue.
func (s *Store) ResumeConversation(ctx context.Context, id string) error {
	return s.taskTx(ctx, func(tx *sql.Tx) error {
		c, e := s.lockConversation(ctx, tx, id)
		if e != nil {
			return e
		}
		if !c.Paused || c.ActiveTask != "" {
			return ErrTaskState
		}
		if _, e = tx.ExecContext(ctx, s.q("UPDATE gopi_conversations SET paused=0 WHERE id=?"), id); e != nil {
			return e
		}
		c.Paused = false
		return s.promoteConversation(ctx, tx, c)
	})
}

func (s *Store) finishConversationTurn(ctx context.Context, tx *sql.Tx, taskID string, state TaskState, result json.RawMessage) error {
	var id string
	e := tx.QueryRowContext(ctx, s.q("SELECT conversation_id FROM gopi_conversation_turns WHERE task_id=?"), taskID).Scan(&id)
	if errors.Is(e, sql.ErrNoRows) {
		return nil
	}
	if e != nil {
		return e
	}
	c, e := s.lockConversation(ctx, tx, id)
	if e != nil {
		return e
	}
	if c.ActiveTask != taskID {
		return ErrChanged
	}
	if _, e = tx.ExecContext(ctx, s.q("UPDATE gopi_conversation_turns SET state=? WHERE task_id=?"), state, taskID); e != nil {
		return e
	}
	if state != Succeeded {
		// Never silently discard a failed turn and continue a potentially modified
		// external world. The input and terminal outcome stay queryable.
		_, e = tx.ExecContext(ctx, s.q("UPDATE gopi_conversations SET active_task='',paused=1 WHERE id=?"), id)
		return e
	}
	var requestRaw string
	if e = tx.QueryRowContext(ctx, s.q("SELECT request FROM gopi_tasks WHERE id=?"), taskID).Scan(&requestRaw); e != nil {
		return e
	}
	var req gopi.Request
	if e = json.Unmarshal([]byte(requestRaw), &req); e != nil {
		return e
	}
	var messageRaw string
	if e = tx.QueryRowContext(ctx, s.q("SELECT message FROM gopi_conversation_turns WHERE task_id=?"), taskID).Scan(&messageRaw); e != nil {
		return e
	}
	var message gopi.Message
	if e = json.Unmarshal([]byte(messageRaw), &message); e != nil {
		return e
	}
	expected := c.Context
	expected.History = append(expected.History, message)
	b, e := json.Marshal(expected)
	if e != nil {
		return e
	}
	if string(b) != requestRaw {
		return ErrChanged
	}
	// Rebuild from the checkpoint ledger, rather than trusting a caller's
	// supplied final text or partial transcript.
	generated, e := s.committedMessages(ctx, tx, taskID, req)
	if e != nil {
		return e
	}
	var supplied gopi.Result
	if e = json.Unmarshal(result, &supplied); e != nil || supplied.Final == nil {
		return ErrChanged
	}
	if len(generated) == 0 || !sameJSON(generated, supplied.Messages) || !sameJSON(generated[len(generated)-1], *supplied.Final) {
		return ErrChanged
	}
	req.History = append(req.History, generated...)
	b, e = json.Marshal(req)
	if e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, s.q("UPDATE gopi_conversations SET active_task='',context_request=? WHERE id=?"), string(b), id); e != nil {
		return e
	}
	c.ActiveTask = ""
	c.Context = req
	return s.promoteConversation(ctx, tx, c)
}
func sameJSON(a, b any) bool {
	x, e := json.Marshal(a)
	if e != nil {
		return false
	}
	y, e := json.Marshal(b)
	return e == nil && string(x) == string(y)
}

type storedStep struct {
	index                    int
	request, response, state string
}

func (s *Store) committedMessages(ctx context.Context, tx *sql.Tx, id string, req gopi.Request) ([]gopi.Message, error) {
	rows, e := tx.QueryContext(ctx, s.q("SELECT step,request,response,state FROM gopi_model_steps WHERE run_id=? ORDER BY step"), id)
	if e != nil {
		return nil, e
	}
	var steps []storedStep
	for rows.Next() {
		var v storedStep
		if e = rows.Scan(&v.index, &v.request, &v.response, &v.state); e != nil {
			rows.Close()
			return nil, e
		}
		steps = append(steps, v)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, e
	}
	if len(steps) == 0 {
		return nil, ErrChanged
	}
	var out []gopi.Message
	appendMessage := func(m gopi.Message) { out = append(out, m); req.History = append(req.History, m) }
	for i, v := range steps {
		if v.index != i || v.state != "done" {
			return nil, ErrChanged
		}
		if i > 0 {
			var raw string
			e = tx.QueryRowContext(ctx, s.q("SELECT messages FROM gopi_steering_steps WHERE run_id=? AND step=?"), id, i).Scan(&raw)
			if e != nil && !errors.Is(e, sql.ErrNoRows) {
				return nil, e
			}
			if e == nil {
				var messages []string
				if e = json.Unmarshal([]byte(raw), &messages); e != nil {
					return nil, e
				}
				if text := gopi.FormatSteering(messages); text != "" {
					appendMessage(gopi.Message{Role: gopi.RoleUser, Content: text})
				}
			}
		}
		b, e := json.Marshal(req)
		if e != nil || string(b) != v.request {
			return nil, ErrChanged
		}
		var step gopi.ModelStep
		var msg gopi.Message
		if json.Unmarshal([]byte(v.response), &step) != nil || step.Validate() != nil || json.Unmarshal(step.Response, &msg) != nil {
			return nil, ErrChanged
		}
		appendMessage(msg)
		if len(msg.ToolCalls) == 0 {
			if i != len(steps)-1 {
				return nil, ErrChanged
			}
			return out, nil
		}
		for j, call := range msg.ToolCalls {
			var raw, state, intent, op string
			e = tx.QueryRowContext(ctx, s.q("SELECT result,state,intent,operation_id FROM gopi_tools WHERE run_id=? AND step=? AND position=?"), id, i, j).Scan(&raw, &state, &intent, &op)
			if e != nil {
				return nil, e
			}
			var in gopi.ToolIntent
			var receipt gopi.ToolResult
			ref := (&Run{id: id}).ref(i, j)
			if state != "done" || op != ref.OperationID || json.Unmarshal([]byte(intent), &in) != nil || !sameJSON(in, step.Tools[j]) || json.Unmarshal([]byte(raw), &receipt) != nil {
				return nil, ErrChanged
			}
			text := receipt.Content
			if receipt.Failed {
				text = "host declined or could not complete the action"
			}
			appendMessage(gopi.Message{Role: gopi.RoleTool, ToolCallID: call.ID, Content: text})
		}
	}
	return nil, fmt.Errorf("%w: no final assistant message", ErrChanged)
}

// CancelConversationInput cancels only an inbox item that has never been
// admitted. Active tasks must use the task cancellation/reconciliation APIs.
func (s *Store) CancelConversationInput(ctx context.Context, id, inputID string) error {
	return s.taskTx(ctx, func(tx *sql.Tx) error {
		c, e := s.lockConversation(ctx, tx, id)
		if e != nil {
			return e
		}
		res, e := tx.ExecContext(ctx, s.q("UPDATE gopi_conversation_turns SET state='cancelled' WHERE conversation_id=? AND input_id=? AND state='pending'"), id, inputID)
		if e != nil {
			return e
		}
		n, e := res.RowsAffected()
		if e != nil {
			return e
		}
		if n != 1 {
			t, e := s.readConversationTurn(ctx, tx, id, inputID)
			if e != nil {
				return e
			}
			if t.State != "cancelled" || t.TaskID == c.ActiveTask {
				return ErrTaskState
			}
		}
		return s.promoteConversation(ctx, tx, c)
	})
}
