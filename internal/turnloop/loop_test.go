package turnloop

import (
	"context"
	"errors"
	"testing"

	"github.com/godeps/gopi/internal/core"
	"github.com/stretchr/testify/require"
)

func TestBudgetAndCancellation(t *testing.T) {
	msg := core.Message{Role: core.RoleAssistant, ToolCalls: []core.ToolCall{{ID: "one"}, {ID: "two"}}}
	calls := 0
	d := Driver{Model: func(context.Context, int) (core.Message, bool, error) { return msg, false, nil }, Tools: func(context.Context, int, core.Message) (bool, error) { calls++; return false, nil }, Finish: func(context.Context, int, core.Message) error { return errors.New("unexpected finish") }}
	require.ErrorIs(t, Run(t.Context(), Limits{Models: 1, Tools: 1}, d), ErrToolBudget)
	require.Zero(t, calls)
	require.ErrorIs(t, Run(t.Context(), Limits{Models: 1, Tools: 2}, d), ErrModelBudget)
	require.Equal(t, 1, calls)
	ctx, cancel := context.WithCancel(t.Context())
	d.Model = func(context.Context, int) (core.Message, bool, error) { cancel(); return msg, false, nil }
	require.ErrorIs(t, Run(ctx, Limits{}, d), context.Canceled)
	require.Equal(t, 1, calls)
}
