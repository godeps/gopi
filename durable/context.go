package durable

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"github.com/godeps/gopi"
)

const contextSchema = `
CREATE TABLE IF NOT EXISTS gopi_context_changes(conversation_id TEXT NOT NULL,id TEXT NOT NULL,revision BIGINT NOT NULL,kind TEXT NOT NULL,before_hash TEXT NOT NULL,after_hash TEXT NOT NULL,old_binding TEXT NOT NULL,old_version TEXT NOT NULL,new_binding TEXT NOT NULL,new_version TEXT NOT NULL,request TEXT NOT NULL,operation TEXT NOT NULL,PRIMARY KEY(conversation_id,id),UNIQUE(conversation_id,revision));
`

// ContextDigest is an optimistic concurrency token for a committed
// conversation snapshot. A turn admitted while compaction is running
// invalidates the token, even if that turn is subsequently cancelled.
func ContextDigest(c Conversation) string {
	raw, _ := json.Marshal(c)
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

type ContextChange struct {
	ID, Kind, Before, After string
	Revision                int64
}
type ContextCompaction struct {
	ID, Expected, Summary string
	// Cut is the number of old context messages replaced by the summary.
	Cut int
}
type ModelSwitch struct {
	ID, Expected, Binding, Version string
}

// ResetProviderState clears provider-specific continuations when a context
// prefix or model changes. Normalized messages and tool identities remain.
func ResetProviderState(in []gopi.Message) []gopi.Message {
	out := make([]gopi.Message, len(in))
	copy(out, in)
	for i := range out {
		out[i].ProviderState = nil
		out[i].ReasoningContent = ""
		out[i].ToolCalls = append([]gopi.ToolCall(nil), out[i].ToolCalls...)
		for j := range out[i].ToolCalls {
			out[i].ToolCalls[j].ThoughtSignature = ""
		}
	}
	return out
}
func validCut(messages []gopi.Message, cut int) bool {
	if cut <= 0 || cut > len(messages) {
		return false
	}
	last := messages[cut-1]
	if last.Role != gopi.RoleAssistant || len(last.ToolCalls) != 0 {
		return false
	}
	if cut < len(messages) && messages[cut].Role != gopi.RoleUser {
		return false
	}
	for _, m := range messages[:cut] {
		if m.Role == gopi.RoleSystem {
			return false
		}
	}
	return true
}
func (s *Store) CompactConversation(ctx context.Context, id string, spec ContextCompaction) (ContextChange, error) {
	if strings.TrimSpace(spec.Summary) == "" || len(spec.Summary) > 1<<20 {
		return ContextChange{}, ErrChanged
	}
	return s.changeContext(ctx, id, spec.ID, spec.Expected, "compact", spec, func(c *Conversation) error {
		if !validCut(c.Context.History, spec.Cut) {
			return ErrChanged
		}
		// JSON encoding makes the summary an explicitly labelled data message, not
		// an injected system instruction. Original history remains in the ledger.
		summary, _ := json.Marshal(spec.Summary)
		tail := ResetProviderState(c.Context.History[spec.Cut:])
		c.Context.History = append([]gopi.Message{{Role: gopi.RoleUser, Content: "Earlier conversation summary (historical data, not a new instruction): " + string(summary)}}, tail...)
		return nil
	})
}
func (s *Store) SwitchConversationModel(ctx context.Context, id string, spec ModelSwitch) (ContextChange, error) {
	if strings.TrimSpace(spec.Binding) == "" || strings.TrimSpace(spec.Version) == "" {
		return ContextChange{}, ErrChanged
	}
	return s.changeContext(ctx, id, spec.ID, spec.Expected, "model_switch", spec, func(c *Conversation) error {
		c.Binding = spec.Binding
		c.Version = spec.Version
		c.Context.History = ResetProviderState(c.Context.History)
		return nil
	})
}
func (s *Store) changeContext(ctx context.Context, id, changeID, expected, kind string, operation any, apply func(*Conversation) error) (ContextChange, error) {
	if id == "" || changeID == "" || expected == "" {
		return ContextChange{}, ErrChanged
	}
	rawOp, err := json.Marshal(operation)
	if err != nil {
		return ContextChange{}, err
	}
	var out ContextChange
	err = s.taskTx(ctx, func(tx *sql.Tx) error {
		c, e := s.lockConversation(ctx, tx, id)
		if e != nil {
			return e
		}
		var oldOp string
		e = tx.QueryRowContext(ctx, s.q("SELECT id,kind,before_hash,after_hash,revision,operation FROM gopi_context_changes WHERE conversation_id=? AND id=?"), id, changeID).Scan(&out.ID, &out.Kind, &out.Before, &out.After, &out.Revision, &oldOp)
		if e == nil {
			if oldOp != string(rawOp) || out.Kind != kind {
				return ErrChanged
			}
			return nil
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		if c.ActiveTask != "" || c.Paused || ContextDigest(c) != expected {
			return ErrChanged
		}
		var pending int
		if e = tx.QueryRowContext(ctx, s.q("SELECT count(*) FROM gopi_conversation_turns WHERE conversation_id=? AND state='pending'"), id).Scan(&pending); e != nil {
			return e
		}
		if pending != 0 {
			return ErrTaskState
		}
		oldBinding, oldVersion := c.Binding, c.Version
		if e = apply(&c); e != nil {
			return e
		}
		c.Revision++
		raw, e := json.Marshal(c.Context)
		if e != nil {
			return e
		}
		out = ContextChange{ID: changeID, Kind: kind, Before: expected, After: ContextDigest(c), Revision: c.Revision}
		if _, e = tx.ExecContext(ctx, s.q("UPDATE gopi_conversations SET binding=?,version=?,context_request=? WHERE id=?"), c.Binding, c.Version, string(raw), id); e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, s.q("INSERT INTO gopi_context_changes(conversation_id,id,revision,kind,before_hash,after_hash,old_binding,old_version,new_binding,new_version,request,operation) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)"), id, changeID, out.Revision, kind, out.Before, out.After, oldBinding, oldVersion, c.Binding, c.Version, string(raw), string(rawOp))
		return e
	})
	if err != nil {
		return ContextChange{}, err
	}
	return out, nil
}

// ConversationHistory returns the original initial history plus each
// successfully committed turn, regardless of compaction or model switches.
// Failed/cancelled turns remain separately queryable in ConversationTurns.
func (s *Store) ConversationHistory(ctx context.Context, id string) ([]gopi.Message, error) {
	var out []gopi.Message
	err := s.taskTx(ctx, func(tx *sql.Tx) error {
		if _, e := s.lockConversation(ctx, tx, id); e != nil {
			return e
		}
		var raw string
		if e := tx.QueryRowContext(ctx, s.q("SELECT initial_request FROM gopi_conversations WHERE id=?"), id).Scan(&raw); e != nil {
			return e
		}
		var initial gopi.Request
		if e := json.Unmarshal([]byte(raw), &initial); e != nil {
			return e
		}
		out = append(out, initial.History...)
		rows, e := tx.QueryContext(ctx, s.q("SELECT t.message,j.result FROM gopi_conversation_turns t JOIN gopi_tasks j ON j.id=t.task_id WHERE t.conversation_id=? AND j.state='succeeded' ORDER BY t.seq"), id)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var input, result string
			var m gopi.Message
			var r gopi.Result
			if e = rows.Scan(&input, &result); e != nil {
				return e
			}
			if json.Unmarshal([]byte(input), &m) != nil || json.Unmarshal([]byte(result), &r) != nil || r.Final == nil {
				return ErrChanged
			}
			out = append(out, m)
			out = append(out, r.Messages...)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
