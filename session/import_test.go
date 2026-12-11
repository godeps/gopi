package session_test

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/ai"
	"github.com/godeps/gopi/durable"
	"github.com/godeps/gopi/session"
	"github.com/stretchr/testify/require"
)

func TestImportSettledCompactedBranch(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	legacy, e := session.New(session.Options{Directory: root, Model: "old-model"})
	require.NoError(t, e)
	for i := 0; i < 8; i++ {
		_, e = legacy.Append(ai.Message{Role: ai.RoleUser, Content: strings.Repeat("question ", 100)})
		require.NoError(t, e)
		_, e = legacy.Append(ai.Message{Role: ai.RoleAssistant, Content: strings.Repeat("answer ", 100)})
		require.NoError(t, e)
	}
	yes, e := legacy.Compact(ctx, summarizer{}, session.CompactionSettings{ReserveTokens: 50, KeepRecentTokens: 80, MaxOutputTokens: 100})
	require.NoError(t, e)
	require.True(t, yes)
	path := legacy.File()
	original, e := os.ReadFile(path)
	require.NoError(t, e)
	store, db, e := durable.OpenSQLite(ctx, filepath.Join(root, "new.db"))
	require.NoError(t, e)
	defer db.Close()
	spec := durable.ConversationSpec{ID: "migrated", Binding: "new-provider-scope", Version: "v1", Initial: gopi.Request{System: "explicit new system"}}
	migrated, e := session.ImportSQL(ctx, store, path, spec)
	require.NoError(t, e)
	require.Equal(t, "migrated", migrated.ID)
	require.Contains(t, migrated.Context.History[0].Content, "summary")
	require.Less(t, len(migrated.Context.History), 16)
	all, e := store.ConversationHistory(ctx, spec.ID)
	require.NoError(t, e)
	require.Len(t, all, 16)
	again, e := session.ImportSQL(ctx, store, path, spec)
	require.NoError(t, e)
	require.Equal(t, migrated, again)
	children, e := store.ConversationTurns(ctx, spec.ID, 0, 100)
	require.NoError(t, e)
	require.Empty(t, children)
	b, e := os.ReadFile(path)
	require.NoError(t, e)
	require.Equal(t, original, b)
	_, e = legacy.Append(ai.Message{Role: ai.RoleUser, Content: "unfinished"})
	require.NoError(t, e)
	_, e = session.ImportSQL(ctx, store, path, spec)
	require.ErrorIs(t, e, durable.ErrUnsettledTranscript)
	_, e = legacy.Append(ai.Message{Role: ai.RoleAssistant, Content: "settled"})
	require.NoError(t, e)
	_, e = session.ImportSQL(ctx, store, path, spec)
	require.ErrorIs(t, e, durable.ErrChanged)
}
func TestRejectIncompleteToolHistoryAndUnrelatedID(t *testing.T) {
	ctx := t.Context()
	s, db, e := durable.OpenSQLite(ctx, filepath.Join(t.TempDir(), "db"))
	require.NoError(t, e)
	defer db.Close()
	h := []gopi.Message{{Role: gopi.RoleUser, Content: "prompt"}, {Role: gopi.RoleAssistant, ToolCalls: []gopi.ToolCall{{ID: "call", Function: gopi.Function{Name: "write", Arguments: "{}"}}}}, {Role: gopi.RoleAssistant, Content: "answer"}}
	hash := sha256.Sum256([]byte("legacy"))
	req := durable.ImportedConversation{Spec: durable.ConversationSpec{ID: "c", Binding: "b", Version: "v1", Initial: gopi.Request{History: h}}, SourceID: "legacy", LeafID: "last", SourceDigest: hex.EncodeToString(hash[:]), ContextHistory: h}
	_, e = s.ImportConversation(ctx, req)
	require.ErrorIs(t, e, durable.ErrUnsettledTranscript)
	req.Spec.Initial.History = []gopi.Message{{Role: gopi.RoleUser, Content: "u"}, {Role: gopi.RoleAssistant, Content: "a"}}
	req.ContextHistory = req.Spec.Initial.History
	_, e = s.CreateConversation(ctx, req.Spec)
	require.NoError(t, e)
	_, e = s.ImportConversation(ctx, req)
	require.ErrorIs(t, e, durable.ErrChanged)
}
