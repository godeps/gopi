// Package temporal drives versioned GoPi tasks through Temporal without
// creating a second effect ledger. Workflows carry identifiers only;
// activities claim exact SQL tasks and use the existing fenced worker.
package temporal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	sdk "go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/godeps/gopi/durable"
	"github.com/godeps/gopi/task"
)

const WorkflowName = "gopi.task.v1"
const ActivityName = "gopi.advance-task.v1"
const WakeSignal = "gopi.wake"

type Ref struct{ ID, Version string }
type Input struct {
	Ref             Ref
	PollInterval    time.Duration
	ActivityTimeout time.Duration
	// StartedChildren is carried across ContinueAsNew.
	StartedChildren []string
}
type Status struct {
	Ref      Ref
	State    durable.TaskState
	Children []Ref
}
type Activities struct {
	Store *durable.Store
	// Resolve must provide a worker for the pinned execution version.
	Resolve func(context.Context, string) (*task.Worker, error)
}

func (a *Activities) Advance(ctx context.Context, ref Ref) (Status, error) {
	var out Status
	if a.Store == nil || a.Resolve == nil || ref.ID == "" || ref.Version == "" {
		return out, errors.New("invalid task activity configuration")
	}
	t, err := a.Store.GetTask(ctx, ref.ID)
	if err != nil {
		return out, err
	}
	if t.Version != ref.Version {
		return out, durable.ErrChanged
	}
	if !t.State.Terminal() && t.State != durable.Waiting && t.State != durable.Blocked {
		w, err := a.Resolve(ctx, ref.Version)
		if err != nil {
			return out, err
		}
		if w == nil || w.Version() != ref.Version {
			return out, durable.ErrChanged
		}
		outcome, runErr := w.RunTask(ctx, ref.ID)
		if runErr != nil && !errors.Is(runErr, durable.ErrNoTask) && !errors.Is(runErr, durable.ErrLeaseLost) && !outcome.State.Terminal() && outcome.State != durable.Blocked {
			return out, runErr
		}
		t, err = a.Store.GetTask(ctx, ref.ID)
		if err != nil {
			return out, err
		}
	}
	children, err := a.Store.Children(ctx, ref.ID)
	if err != nil {
		return out, err
	}
	out = Status{Ref: ref, State: t.State}
	for _, child := range children {
		if !child.State.Terminal() {
			out.Children = append(out.Children, Ref{child.ID, child.Version})
		}
	}
	return out, nil
}
func ID(ref Ref) string {
	h := sha256.Sum256([]byte(ref.Version + "\x00" + ref.ID))
	return "gopi-" + hex.EncodeToString(h[:])
}
func Register(w worker.Worker, a *Activities) error {
	if w == nil || a == nil || a.Store == nil || a.Resolve == nil {
		return errors.New("explicit Temporal worker and SQL activity authority required")
	}
	w.RegisterWorkflowWithOptions(Workflow, workflow.RegisterOptions{Name: WorkflowName})
	w.RegisterActivityWithOptions(a.Advance, activity.RegisterOptions{Name: ActivityName})
	return nil
}

// Workflow delegates all decisions about effect execution and task state to
// SQL. A duplicate or expired activity claim cannot re-dispatch uncertain
// work. Waiting/blocked tasks can be awakened by a host signal or bounded poll.
// Child workflows are independently scheduled and abandoned on parent close,
// so detached child tasks can finish without the parent process.
func Workflow(ctx workflow.Context, in Input) (Status, error) {
	if in.Ref.ID == "" || in.Ref.Version == "" {
		return Status{}, sdk.NewNonRetryableApplicationError("invalid task reference", "invalid_ref", nil)
	}
	if in.PollInterval < time.Second {
		in.PollInterval = 5 * time.Second
	}
	if in.ActivityTimeout <= 0 {
		in.ActivityTimeout = 10 * time.Minute
	}
	act := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: in.ActivityTimeout, RetryPolicy: &sdk.RetryPolicy{InitialInterval: time.Second, MaximumAttempts: 3}})
	wake := workflow.GetSignalChannel(ctx, WakeSignal)
	started := map[string]bool{}
	for _, id := range in.StartedChildren {
		started[id] = true
	}
	for i := 0; i < 200; i++ {
		var status Status
		if err := workflow.ExecuteActivity(act, ActivityName, in.Ref).Get(act, &status); err != nil {
			return Status{}, err
		}
		for _, child := range status.Children {
			id := ID(child)
			if started[id] {
				continue
			}
			childCtx := workflow.WithChildOptions(ctx, workflow.ChildWorkflowOptions{WorkflowID: id, ParentClosePolicy: enumspb.PARENT_CLOSE_POLICY_ABANDON, WorkflowIDReusePolicy: enumspb.WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE_FAILED_ONLY})
			f := workflow.ExecuteChildWorkflow(childCtx, WorkflowName, Input{Ref: child, PollInterval: in.PollInterval, ActivityTimeout: in.ActivityTimeout})
			var execution workflow.Execution
			if err := f.GetChildWorkflowExecution().Get(ctx, &execution); err != nil {
				if !sdk.IsWorkflowExecutionAlreadyStartedError(err) {
					return status, err
				}
			}
			started[id] = true
			in.StartedChildren = append(in.StartedChildren, id)
		}
		if status.State.Terminal() {
			return status, nil
		}
		timerCtx, cancel := workflow.WithCancel(ctx)
		timer := workflow.NewTimer(timerCtx, in.PollInterval)
		selector := workflow.NewSelector(ctx)
		selector.AddFuture(timer, func(workflow.Future) {})
		selector.AddReceive(wake, func(c workflow.ReceiveChannel, _ bool) { var ignored string; c.Receive(ctx, &ignored); cancel() })
		selector.Select(ctx)
		cancel()
		if ctx.Err() != nil {
			return status, ctx.Err()
		}
	}
	return Status{}, workflow.NewContinueAsNewError(ctx, WorkflowName, in)
}
