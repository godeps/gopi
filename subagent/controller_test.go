package subagent_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/durable"
	"github.com/godeps/gopi/subagent"
	"github.com/godeps/gopi/task"
	"github.com/stretchr/testify/require"
)

func TestScopedIdempotentSpawnAndChildWait(t *testing.T) {
	ctx := t.Context()
	s, db, err := durable.OpenSQLite(ctx, filepath.Join(t.TempDir(), "child.db"))
	require.NoError(t, err)
	defer db.Close()
	_, err = task.SubmitAgent(ctx, s, durable.TaskSpec{ID: "parent", Binding: "p", Version: "parent-v1"}, gopi.Request{})
	require.NoError(t, err)
	_, lease, err := s.ClaimTask(ctx, "p", "parent-v1", time.Second)
	require.NoError(t, err)
	allowed := false
	c, err := subagent.New(s, func(context.Context, durable.Lease, subagent.Spec) (bool, error) { return allowed, nil })
	require.NoError(t, err)
	spec := subagent.Spec{Key: "delegate-1", Binding: "child-scope", Version: "child-v1", Request: gopi.Request{History: []gopi.Message{{Role: gopi.RoleUser, Content: "research"}}}}
	_, err = c.Spawn(ctx, lease, spec)
	require.Error(t, err)
	allowed = true
	child, err := c.Spawn(ctx, lease, spec)
	require.NoError(t, err)
	again, err := c.Spawn(ctx, lease, spec)
	require.NoError(t, err)
	require.Equal(t, child.ID, again.ID)
	bad := spec
	bad.Binding = "different"
	_, err = c.Spawn(ctx, lease, bad)
	require.ErrorIs(t, err, durable.ErrChanged)
	_, err = c.Status(ctx, "other", child.ID)
	require.Error(t, err)
	_, ready, err := c.Wait(ctx, lease, child.ID)
	require.NoError(t, err)
	require.False(t, ready)
	_, err = c.Spawn(ctx, lease, spec)
	require.ErrorIs(t, err, durable.ErrLeaseLost)
	_, childLease, err := s.ClaimTask(ctx, "child", "child-v1", time.Second)
	require.NoError(t, err)
	require.NoError(t, s.FinishTask(ctx, childLease, durable.Succeeded, []byte(`"result"`)))
	_, lease, err = s.ClaimTask(ctx, "p2", "parent-v1", time.Second)
	require.NoError(t, err)
	done, ready, err := c.Wait(ctx, lease, child.ID)
	require.NoError(t, err)
	require.True(t, ready)
	require.JSONEq(t, `"result"`, string(done.Result))
}
