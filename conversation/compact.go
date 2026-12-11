package conversation

import (
	"context"
	"database/sql"
	"errors"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/ai"
	"github.com/godeps/gopi/durable"
)

// Compact is the legacy convenience wrapper for ledger-backed compaction.
// A change ID identifies a single immutable summary attempt. New callers
// should use CompactDurable with an independently pinned summary binding
// and an explicit reconciler.
func (c *Conversation) Compact(ctx context.Context, changeID string, model ai.Compactor, keepRecentMessages, maxOutputTokens int) (durable.ContextChange, error) {
	if model == nil || changeID == "" || keepRecentMessages < 1 || maxOutputTokens < 1 {
		return durable.ContextChange{}, durable.ErrChanged
	}
	old, e := c.store.ReadCompactionSpec(ctx, c.id, changeID)
	if e == nil {
		if old.MaxOutputTokens != maxOutputTokens {
			return durable.ContextChange{}, durable.ErrChanged
		}
		return c.CompactDurable(ctx, old, model, nil)
	}
	if !errors.Is(e, sql.ErrNoRows) {
		return durable.ContextChange{}, e
	}
	state, e := c.State(ctx)
	if e != nil {
		return durable.ContextChange{}, e
	}
	if state.ActiveTask != "" || state.Paused {
		return durable.ContextChange{}, durable.ErrTaskState
	}
	h := state.Context.History
	cut := len(h) - keepRecentMessages
	for cut > 0 {
		if h[cut-1].Role == gopi.RoleAssistant && len(h[cut-1].ToolCalls) == 0 && h[cut].Role == gopi.RoleUser {
			break
		}
		cut--
	}
	if cut <= 0 {
		return durable.ContextChange{}, errors.New("no complete turn eligible for compaction")
	}
	return c.CompactDurable(ctx, durable.CompactionSpec{ID: changeID, Expected: durable.ContextDigest(state), SummaryBinding: "legacy:" + state.Binding, Cut: cut, MaxOutputTokens: maxOutputTokens}, model, nil)
}
