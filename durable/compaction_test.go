package durable

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/ai"
	"github.com/stretchr/testify/require"
)

type compactFunc func(context.Context, ai.CompactRequest) (ai.CompactResult, error)

func (f compactFunc) Compact(c context.Context, r ai.CompactRequest) (ai.CompactResult, error) {
	return f(c, r)
}

func TestDurableCompactionReceiptAndUnknown(t *testing.T) {
	ctx := t.Context()
	s, db, e := OpenSQLite(ctx, filepath.Join(t.TempDir(), "summary.db"))
	require.NoError(t, e)
	defer db.Close()
	c, e := s.CreateConversation(ctx, ConversationSpec{ID: "chat", Binding: "model", Version: "v1", Initial: gopi.Request{History: []gopi.Message{{Role: gopi.RoleUser, Content: "fact"}, {Role: gopi.RoleAssistant, Content: "answer"}, {Role: gopi.RoleUser, Content: "later"}, {Role: gopi.RoleAssistant, Content: "reply"}}}})
	require.NoError(t, e)
	spec := CompactionSpec{ID: "summary1", Expected: ContextDigest(c), SummaryBinding: "summary-model", Cut: 2, MaxOutputTokens: 100}
	calls := 0
	model := compactFunc(func(context.Context, ai.CompactRequest) (ai.CompactResult, error) {
		calls++
		return ai.CompactResult{}, errors.New("response lost")
	})
	_, e = s.GenerateCompaction(ctx, c.ID, spec, model, nil)
	require.ErrorIs(t, e, ErrUnknown)
	_, e = s.GenerateCompaction(ctx, c.ID, spec, model, nil)
	require.ErrorIs(t, e, ErrUnknown)
	require.Equal(t, 1, calls)
	receipt := func(_ context.Context, _ string, r CompactionRequest) (ai.CompactResult, bool, error) {
		require.Contains(t, r.Prompt, "fact")
		return ai.CompactResult{Text: "retained fact"}, true, nil
	}
	change, e := s.GenerateCompaction(ctx, c.ID, spec, model, receipt)
	require.NoError(t, e)
	require.EqualValues(t, 1, change.Revision)
	again, e := s.GenerateCompaction(ctx, c.ID, spec, model, nil)
	require.NoError(t, e)
	require.Equal(t, change, again)
	require.Equal(t, 1, calls)
	state, e := s.GetConversation(ctx, c.ID)
	require.NoError(t, e)
	require.Contains(t, state.Context.History[0].Content, "retained fact")
	history, e := s.ConversationHistory(ctx, c.ID)
	require.NoError(t, e)
	require.Len(t, history, 4)
}
