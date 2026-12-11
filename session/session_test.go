package session_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/godeps/gopi/ai"
	"github.com/godeps/gopi/session"
	"github.com/stretchr/testify/require"
)

type summarizer struct {
	truncated bool
	before    func()
}

func (s summarizer) Compact(_ context.Context, _ ai.CompactRequest) (ai.CompactResult, error) {
	if s.before != nil {
		s.before()
	}
	return ai.CompactResult{Text: "summary", Truncated: s.truncated}, nil
}
func TestSessionPersistenceForkAndCompaction(t *testing.T) {
	s, err := session.New(session.Options{Directory: t.TempDir(), Model: "m"})
	require.NoError(t, err)
	_, err = s.Append(ai.Message{Role: ai.RoleUser, Content: "before first answer"})
	require.NoError(t, err)
	if runtime.GOOS != "windows" {
		st, err := os.Stat(s.File())
		require.NoError(t, err)
		require.EqualValues(t, 0600, st.Mode().Perm())
	}
	s, err = session.Open(s.File())
	require.NoError(t, err)
	ctx, err := s.Context()
	require.NoError(t, err)
	require.Len(t, ctx, 1)
	for i := 0; i < 5; i++ {
		_, err = s.Append(ai.Message{Role: ai.RoleUser, Content: strings.Repeat("question ", 100)})
		require.NoError(t, err)
		_, err = s.Append(ai.Message{Role: ai.RoleAssistant, Content: strings.Repeat("answer ", 100)})
		require.NoError(t, err)
	}
	original, err := s.History()
	require.NoError(t, err)
	settings := session.CompactionSettings{ReserveTokens: 50, KeepRecentTokens: 80, MaxOutputTokens: 100}
	changed, err := s.Compact(t.Context(), summarizer{truncated: true}, settings)
	require.Error(t, err)
	require.False(t, changed)
	history, err := s.History()
	require.NoError(t, err)
	require.Len(t, history, len(original))
	changed, err = s.Compact(t.Context(), summarizer{}, settings)
	require.NoError(t, err)
	require.True(t, changed)
	ctx, err = s.Context()
	require.NoError(t, err)
	require.Contains(t, ctx[0].Content, "summary")
	history, err = s.History()
	require.NoError(t, err)
	require.Len(t, history, len(original)+1)
	fork, err := s.Fork()
	require.NoError(t, err)
	require.NotEqual(t, s.ID(), fork.ID())
	_, err = fork.Append(ai.Message{Role: ai.RoleUser, Content: "child"})
	require.NoError(t, err)
	reload, err := session.Open(fork.File())
	require.NoError(t, err)
	require.Equal(t, fork.LeafID(), reload.LeafID())
	require.NotEqual(t, s.LeafID(), fork.LeafID())
}
func TestSessionRejectsCyclicParent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.jsonl")
	require.NoError(t, os.WriteFile(path, []byte("{\"type\":\"EntrySession\",\"id\":\"s\"}\n{\"type\":\"EntryMessage\",\"id\":\"a\",\"parentID\":\"a\",\"message\":{\"role\":\"user\",\"content\":\"x\"}}\n"), 0600))
	_, err := session.Open(path)
	require.Error(t, err)
}
