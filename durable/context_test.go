package durable

import (
	"path/filepath"
	"testing"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/ai"
	"github.com/stretchr/testify/require"
)

func TestConversationCompactionAndModelSwitch(t *testing.T) {
	ctx := t.Context()
	s, db, err := OpenSQLite(ctx, filepath.Join(t.TempDir(), "context.db"))
	require.NoError(t, err)
	defer db.Close()
	initial := gopi.Request{System: "fixed", History: []gopi.Message{
		{Role: gopi.RoleUser, Content: "first"}, {Role: gopi.RoleAssistant, Content: "answer"},
		{Role: gopi.RoleUser, Content: "next"}, {Role: gopi.RoleAssistant, Content: "reply", ProviderState: &ai.ProviderState{Provider: ai.Provider("OpenAI"), Model: "old"}, ReasoningContent: "old reasoning"},
	}}
	spec := ConversationSpec{ID: "c", Binding: "old", Version: "v1", Initial: initial}
	c, err := s.CreateConversation(ctx, spec)
	require.NoError(t, err)
	comp := ContextCompaction{ID: "compact-1", Expected: ContextDigest(c), Summary: "First turn retained", Cut: 2}
	change, err := s.CompactConversation(ctx, c.ID, comp)
	require.NoError(t, err)
	require.EqualValues(t, 1, change.Revision)
	again, err := s.CompactConversation(ctx, c.ID, comp)
	require.NoError(t, err)
	require.Equal(t, change, again)
	c, err = s.GetConversation(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, change.After, ContextDigest(c))
	require.Len(t, c.Context.History, 3)
	require.Contains(t, c.Context.History[0].Content, "First turn retained")
	require.Nil(t, c.Context.History[2].ProviderState)
	require.Empty(t, c.Context.History[2].ReasoningContent)
	history, err := s.ConversationHistory(ctx, c.ID)
	require.NoError(t, err)
	require.Len(t, history, 4)
	require.NotNil(t, history[3].ProviderState)
	_, err = s.SwitchConversationModel(ctx, c.ID, ModelSwitch{ID: "stale", Expected: comp.Expected, Binding: "new", Version: "v2"})
	require.ErrorIs(t, err, ErrChanged)
	sw := ModelSwitch{ID: "switch", Expected: ContextDigest(c), Binding: "new", Version: "v2"}
	_, err = s.SwitchConversationModel(ctx, c.ID, sw)
	require.NoError(t, err)
	c, err = s.CreateConversation(ctx, spec)
	require.NoError(t, err)
	require.Equal(t, "new", c.Binding)
	require.Equal(t, "v2", c.Version)
	require.EqualValues(t, 2, c.Revision)
	turn, err := s.EnqueueConversation(ctx, c.ID, "1", gopi.Message{Role: gopi.RoleUser, Content: "later"})
	require.NoError(t, err)
	task, err := s.GetTask(ctx, turn.TaskID)
	require.NoError(t, err)
	require.Equal(t, "new", task.Binding)
	require.Equal(t, "v2", task.Version)
	_, err = s.SwitchConversationModel(ctx, c.ID, ModelSwitch{ID: "busy", Expected: ContextDigest(c), Binding: "bad", Version: "v3"})
	require.ErrorIs(t, err, ErrChanged)
}
