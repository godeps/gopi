package durable

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"strings"
)

// ChildSpec is supplied by the host after it authorizes the child's model,
// resources, scope and budget. It never inherits permissions automatically.
type ChildSpec struct {
	Key, Binding, Version string
	Request               json.RawMessage
}

func ChildTaskID(parent, key string) string {
	raw, _ := json.Marshal([]string{parent, key})
	sum := sha256.Sum256(raw)
	return "child:" + hex.EncodeToString(sum[:])
}

// SpawnChild pins a child identity to the parent's current lease and a stable
// host-assigned key (for example a logical tool operation ID). Replayed spawn
// requests cannot create a second child. This is a host API, not an implicit
// model tool or authorization mechanism.
func (s *Store) SpawnChild(ctx context.Context, l Lease, spec ChildSpec) (Task, error) {
	if strings.TrimSpace(spec.Key) == "" || spec.Binding == "" || spec.Version == "" || !json.Valid(spec.Request) {
		return Task{}, ErrChanged
	}
	var child Task
	err := s.taskTx(ctx, func(tx *sql.Tx) error {
		if e := s.fence(ctx, tx, l); e != nil {
			return e
		}
		if e := s.checkCancellation(ctx, tx, l.TaskID); e != nil {
			return e
		}
		return s.submitTask(ctx, tx, TaskSpec{ID: ChildTaskID(l.TaskID, spec.Key), ParentID: l.TaskID, Binding: spec.Binding, Version: spec.Version, Request: spec.Request}, &child)
	})
	if err != nil {
		return Task{}, err
	}
	return child, nil
}

// Child reads only a direct child of the specified parent. Tenant and
// principal authorization remain the host's responsibility.
func (s *Store) Child(ctx context.Context, parent, id string) (Task, error) {
	if parent == "" || id == "" {
		return Task{}, ErrChanged
	}
	return scanTask(s.db.QueryRowContext(ctx, s.q("SELECT "+taskFields+" FROM gopi_tasks WHERE id=? AND parent_id=?"), id, parent))
}
