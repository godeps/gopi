package gopi

import (
	"errors"
	"time"
)

// ErrSuspended means a checkpoint owner has durably yielded its task.
var ErrSuspended = errors.New("gopi: task suspended")

// UsageSummary counts checkpointed model messages, including replay. These
// are logical transcript totals, not a billing ledger. Zero usage can mean
// the provider did not report it; ReportedSteps records the coverage.
type UsageSummary struct {
	ReportedSteps    int
	InputTokens      int64
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
}

func (s *UsageSummary) add(u Usage) {
	if u.ContextTokens() <= 0 {
		return
	}
	s.ReportedSteps++
	s.InputTokens += int64(u.PromptTokens)
	s.OutputTokens += int64(u.CompletionTokens)
	s.CacheReadTokens += int64(u.CachedTokens())
	s.CacheWriteTokens += int64(u.CacheWriteTokens())
}

// Result contains the messages added by the loop, excluding the caller's
// input history. On error it contains only checkpoint-observed messages;
// Final is populated only after a complete assistant answer.
type Result struct {
	Final      *Message
	Messages   []Message
	ModelSteps int
	ToolSteps  int
	Usage      UsageSummary
}

type EventKind string

const (
	RunStarted       EventKind = "run_started"
	ModelObserved    EventKind = "model_observed"
	ToolObserved     EventKind = "tool_observed"
	SteeringObserved EventKind = "steering_observed"
	RunCompleted     EventKind = "run_completed"
	RunFailed        EventKind = "run_failed"
	RunSuspended     EventKind = "run_suspended"
)

// Event is a synchronous observation of the loop, not a durable outbox.
// Observations can recur during replay. It carries neither tool arguments nor
// model content. Attempted indicates that the Model callback was entered;
// it does not imply a new successful request or charge.
type Event struct {
	Kind      EventKind
	Step      int
	Index     int
	Tool      string
	Attempted bool
	Failed    bool
	Usage     UsageSummary
	Duration  time.Duration
	StepUsage Usage
}

func (r *Runner) emit(e Event) {
	if r.cfg.OnEvent != nil {
		r.cfg.OnEvent(e)
	}
}
