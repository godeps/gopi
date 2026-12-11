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

// ImportedConversation records the provenance of a read-only, offline
// transcript migration. Imported messages are historical data, not effect
// receipts. A caller must independently settle any uncertain legacy effects.
type ImportedConversation struct {
	Spec                           ConversationSpec
	SourceID, LeafID, SourceDigest string
	// ContextHistory may be a compacted projection of Initial.History.
	// Both the original history and this projection must end at a settled turn.
	ContextHistory []gopi.Message
}

const importSchema = `
CREATE TABLE IF NOT EXISTS gopi_conversation_imports(conversation_id TEXT PRIMARY KEY,source_id TEXT NOT NULL,leaf_id TEXT NOT NULL,source_digest TEXT NOT NULL,import_digest TEXT NOT NULL);
`

var ErrUnsettledTranscript = errors.New("gopi: transcript does not end at a settled turn")

// ValidateSettledTranscript rejects orphaned/duplicate tool results, missing
// tool receipts, unfinished user turns and unsupported roles. It does not
// establish that an external side effect actually occurred.
func ValidateSettledTranscript(history []gopi.Message) error {
	pending := map[string]bool{}
	for _, m := range history {
		if len(pending) > 0 && m.Role != gopi.RoleTool {
			return ErrUnsettledTranscript
		}
		switch m.Role {
		case gopi.RoleUser, gopi.RoleSystem:
			if len(m.ToolCalls) > 0 || m.ToolCallID != "" {
				return ErrUnsettledTranscript
			}
		case gopi.RoleAssistant:
			if m.ToolCallID != "" {
				return ErrUnsettledTranscript
			}
			for _, c := range m.ToolCalls {
				if c.ID == "" || c.Function.Name == "" || pending[c.ID] {
					return ErrUnsettledTranscript
				}
				pending[c.ID] = true
			}
		case gopi.RoleTool:
			if len(m.ToolCalls) > 0 || !pending[m.ToolCallID] {
				return ErrUnsettledTranscript
			}
			delete(pending, m.ToolCallID)
		default:
			return ErrUnsettledTranscript
		}
	}
	if len(pending) > 0 {
		return ErrUnsettledTranscript
	}
	if len(history) > 0 {
		last := history[len(history)-1]
		if last.Role != gopi.RoleAssistant || len(last.ToolCalls) > 0 || strings.TrimSpace(last.Content) == "" {
			return ErrUnsettledTranscript
		}
	}
	return nil
}

// ImportConversation atomically creates a new SQL conversation from an
// explicitly authorized settled transcript. It preserves original history,
// uses the supplied active context, and never creates historical tasks or
// effect receipts. Repeating the identical import is idempotent even after
// later turns; an existing unrelated ID or changed snapshot is rejected.
func (s *Store) ImportConversation(ctx context.Context, in ImportedConversation) (Conversation, error) {
	spec := in.Spec
	if strings.TrimSpace(spec.ID) == "" || spec.Binding == "" || spec.Version == "" || in.SourceID == "" || len(in.SourceDigest) != 64 {
		return Conversation{}, ErrChanged
	}
	if _, e := hex.DecodeString(in.SourceDigest); e != nil {
		return Conversation{}, ErrChanged
	}
	if e := ValidateSettledTranscript(spec.Initial.History); e != nil {
		return Conversation{}, e
	}
	if e := ValidateSettledTranscript(in.ContextHistory); e != nil {
		return Conversation{}, e
	}
	if (len(spec.Initial.History) == 0) != (len(in.ContextHistory) == 0) {
		return Conversation{}, ErrChanged
	}
	if len(spec.Initial.History) > 0 && (len(in.ContextHistory) == 0 || in.LeafID == "") {
		return Conversation{}, ErrChanged
	}
	// The last settled answer must agree; only earlier context may be
	// summarized. Never adopt provider-native continuations across imports.
	if n := len(spec.Initial.History); n > 0 {
		last := spec.Initial.History[n-1]
		tail := in.ContextHistory[len(in.ContextHistory)-1]
		if last.Content != tail.Content {
			return Conversation{}, ErrChanged
		}
	}
	active := spec.Initial
	active.History = ResetProviderState(in.ContextHistory)
	initial, e := json.Marshal(spec.Initial)
	if e != nil {
		return Conversation{}, e
	}
	current, e := json.Marshal(active)
	if e != nil {
		return Conversation{}, e
	}
	raw, e := json.Marshal(in)
	if e != nil || len(raw) > 64<<20 {
		return Conversation{}, ErrChanged
	}
	digest := sha256.Sum256(raw)
	identity := hex.EncodeToString(digest[:])
	var out Conversation
	e = s.taskTx(ctx, func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, s.q("INSERT INTO gopi_conversations(id,binding,version,initial_request,context_request) VALUES(?,?,?,?,?) ON CONFLICT(id) DO NOTHING"), spec.ID, spec.Binding, spec.Version, string(initial), string(current))
		if e != nil {
			return e
		}
		n, e := res.RowsAffected()
		if e != nil {
			return e
		}
		if n == 1 {
			if _, e = tx.ExecContext(ctx, s.q("INSERT INTO gopi_conversation_imports(conversation_id,source_id,leaf_id,source_digest,import_digest) VALUES(?,?,?,?,?)"), spec.ID, in.SourceID, in.LeafID, in.SourceDigest, identity); e != nil {
				return e
			}
		} else {
			var prior string
			e = tx.QueryRowContext(ctx, s.q("SELECT import_digest FROM gopi_conversation_imports WHERE conversation_id=?"), spec.ID).Scan(&prior)
			if errors.Is(e, sql.ErrNoRows) {
				return ErrChanged
			}
			if e != nil {
				return e
			}
			if prior != identity {
				return ErrChanged
			}
		}
		out, e = scanConversation(tx.QueryRowContext(ctx, s.q("SELECT "+conversationFields+" FROM gopi_conversations WHERE id=?"), spec.ID))
		return e
	})
	if e != nil {
		return Conversation{}, e
	}
	return out, nil
}
