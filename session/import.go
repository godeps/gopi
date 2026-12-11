package session

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"slices"

	"github.com/godeps/gopi/durable"
	tree "github.com/godeps/gopi/internal/session"
)

// ImportSQL takes a consistent snapshot of the currently selected branch.
// Callers must stop the old session writer and settle external effects first.
// New model configuration and tool grants are explicit; legacy grants are
// never inherited. The source file is not modified or deleted.
func ImportSQL(ctx context.Context, store *durable.Store, path string, spec durable.ConversationSpec) (durable.Conversation, error) {
	if store == nil || path == "" || len(spec.Initial.History) != 0 {
		return durable.Conversation{}, errors.New("explicit source, store and empty initial history required")
	}
	st, e := os.Stat(path)
	if e != nil {
		return durable.Conversation{}, e
	}
	if !st.Mode().IsRegular() || st.Size() > 64<<20 {
		return durable.Conversation{}, errors.New("invalid or oversized source session")
	}
	s, e := Open(path)
	if e != nil {
		return durable.Conversation{}, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken != nil {
		return durable.Conversation{}, s.broken
	}
	es := s.manager.GetBranch(s.manager.LeafID())
	slices.Reverse(es)
	// Hash the actual selected branch including compaction/model metadata;
	// preserve original usage and messages, but never replay old commands.
	raw, e := json.Marshal(es)
	if e != nil {
		return durable.Conversation{}, e
	}
	sum := sha256.Sum256(raw)
	for _, entry := range es {
		if m, ok := entry.(tree.SessionMessageEntry); ok {
			msg := m.Message
			msg.Usage = m.Usage
			spec.Initial.History = append(spec.Initial.History, msg)
		}
	}
	active := tree.ModelMessages(s.manager.BuildContext())
	return store.ImportConversation(ctx, durable.ImportedConversation{Spec: spec, SourceID: s.manager.ID(), LeafID: s.manager.LeafID(), SourceDigest: hex.EncodeToString(sum[:]), ContextHistory: active})
}
