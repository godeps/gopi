// Package session exposes the Phi transcript tree as a single-writer local
// resource. Transcript writes are separate from durable execution checkpoints;
// hosts must not mistake these JSONL files for an atomic effect ledger.
package session

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"sync"

	"github.com/godeps/gopi/ai"
	tree "github.com/godeps/gopi/internal/session"
	compact "github.com/godeps/gopi/internal/session/compaction"
)

type Options struct {
	Directory string
	Cwd       string
	Model     string
	ParentID  string
}
type Session struct {
	mu      sync.Mutex
	manager *tree.Manager
	broken  error
}
type Entry struct {
	ID       string
	ParentID string
	Type     string
	Message  *ai.Message
	Model    string
	Summary  string
}
type CompactionSettings struct {
	ReserveTokens, KeepRecentTokens int
	MaxOutputTokens, ContextWindow  int
}

var ErrChanged = errors.New("session changed during compaction")
var ErrInvalidSession = errors.New("session write failed; reopen and reconcile before continuing")

// New creates an explicit in-memory session when Directory is empty, otherwise
// it immediately persists a private transcript in the trusted directory.
func New(o Options) (*Session, error) {
	opts := []tree.ManagerOption{tree.WithModel(o.Model), tree.WithParent(o.ParentID)}
	if o.Directory != "" {
		if err := os.MkdirAll(o.Directory, 0o700); err != nil {
			return nil, err
		}
		opts = append(opts, tree.WithSessionDir(o.Directory), tree.WithImmediateFlush())
	}
	m, err := tree.NewSessionManager(o.Cwd, opts...)
	if err != nil {
		return nil, err
	}
	return &Session{manager: m}, nil
}

// Open requires an explicit trusted file, not a global session search or a
// user-controlled path. The caller must enforce exclusive cross-process access.
func Open(path string) (*Session, error) {
	if path == "" {
		return nil, errors.New("session file required")
	}
	m, err := tree.OpenImmediateSession(path)
	if err != nil {
		return nil, err
	}
	return &Session{manager: m}, nil
}
func (s *Session) ID() string     { return s.manager.ID() }
func (s *Session) File() string   { return s.manager.File() }
func (s *Session) Model() string  { return s.manager.ModelName() }
func (s *Session) LeafID() string { return s.manager.LeafID() }
func (s *Session) SetModel(model string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken != nil {
		return s.broken
	}
	if err := s.manager.SetModel(model); err != nil {
		s.broken = errors.Join(ErrInvalidSession, err)
		return s.broken
	}
	return nil
}
func cloneMessage(m ai.Message) (ai.Message, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return ai.Message{}, err
	}
	var out ai.Message
	err = json.Unmarshal(raw, &out)
	return out, err
}
func (s *Session) Append(m ai.Message) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken != nil {
		return "", s.broken
	}
	if m.Role != ai.RoleUser && m.Role != ai.RoleAssistant && m.Role != ai.RoleTool && m.Role != ai.RoleSystem {
		return "", errors.New("invalid message role")
	}
	m, err := cloneMessage(m)
	if err != nil {
		return "", err
	}
	id, err := s.manager.Append(m)
	if err != nil {
		s.broken = errors.Join(ErrInvalidSession, err)
		return "", s.broken
	}
	return id, nil
}

// History returns the full selected branch, including compaction records and
// the original pre-compaction messages. It does not expose mutable tree nodes.
func (s *Session) History() ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken != nil {
		return nil, s.broken
	}
	es := s.manager.GetBranch(s.manager.LeafID())
	slices.Reverse(es)
	out := make([]Entry, 0, len(es))
	for _, e := range es {
		v := Entry{ID: e.GetID(), Type: e.GetType()}
		if p := e.GetParent(); p != nil {
			v.ParentID = *p
		}
		switch x := e.(type) {
		case tree.SessionMessageEntry:
			msg := x.Message
			msg.Usage = x.Usage
			m, err := cloneMessage(msg)
			if err != nil {
				return nil, err
			}
			v.Message = &m
		case tree.ModelChangeEntry:
			v.Model = x.Model
		case tree.CompactionEntry:
			v.Summary = x.Compaction.Summary
		}
		out = append(out, v)
	}
	return out, nil
}
func (s *Session) Context() ([]ai.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken != nil {
		return nil, s.broken
	}
	es := tree.ModelMessages(s.manager.BuildContext())
	out := make([]ai.Message, 0, len(es))
	for _, m := range es {
		v, err := cloneMessage(m)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}
func (s *Session) Fork() (*Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken != nil {
		return nil, s.broken
	}
	m, err := s.manager.Fork()
	if err != nil {
		return nil, err
	}
	return &Session{manager: m}, nil
}
func (s *Session) EstimatedTokens() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken != nil {
		return 0, s.broken
	}
	return compact.EstimateContextTokens(s.manager.BuildContext()), nil
}

// Compact uses Phi's cut-point and summary algorithms. A summary computed
// outside the lock is discarded if another writer advances the branch.
func (s *Session) Compact(ctx context.Context, model ai.Compactor, settings CompactionSettings) (bool, error) {
	if model == nil {
		return false, errors.New("compaction model required")
	}
	cfg, err := compact.NewSettings(settings.ReserveTokens, settings.KeepRecentTokens)
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	if s.broken != nil {
		err = s.broken
		s.mu.Unlock()
		return false, err
	}
	leaf := s.manager.LeafID()
	prep, err := compact.PrepareCompact(s.manager.BuildContext(), cfg)
	s.mu.Unlock()
	if err != nil {
		return false, err
	}
	if prep.FirstKeptEntryId == "" {
		return false, nil
	}
	prep.Limits = compact.OutputLimits{MaxTokens: settings.MaxOutputTokens, ContextWindow: settings.ContextWindow}
	c, err := compact.Compact(ctx, *prep, model)
	if err != nil {
		return false, err
	}
	if err = ctx.Err(); err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken != nil {
		return false, s.broken
	}
	if s.manager.LeafID() != leaf {
		return false, ErrChanged
	}
	if _, err = s.manager.AppendCompaction(c); err != nil {
		s.broken = errors.Join(ErrInvalidSession, err)
		return false, s.broken
	}
	return true, nil
}
