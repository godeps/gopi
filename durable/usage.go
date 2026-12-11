package durable

import (
	"context"
	"encoding/json"

	"github.com/godeps/gopi"
)

// UsageReceipt is one committed provider message observation, keyed by run
// and step. It excludes pending/uncertain model dispatches and never counts
// a replay as an additional receipt.
type UsageReceipt struct {
	RunID string
	Step  int
	Usage gopi.Usage
}

// ModelUsage reads committed model checkpoints. The host must authorize
// access to runID. Zero usage denotes unreported usage, not a zero bill.
func (s *Store) ModelUsage(ctx context.Context, runID string) ([]UsageReceipt, error) {
	rows, err := s.db.QueryContext(ctx, s.q("SELECT step,response FROM gopi_model_steps WHERE run_id=? AND state='done' ORDER BY step"), runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UsageReceipt
	for rows.Next() {
		var step int
		var raw string
		if err = rows.Scan(&step, &raw); err != nil {
			return nil, err
		}
		var saved gopi.ModelStep
		if json.Unmarshal([]byte(raw), &saved) != nil || saved.Validate() != nil {
			return nil, ErrChanged
		}
		var msg gopi.Message
		if json.Unmarshal(saved.Response, &msg) != nil {
			return nil, ErrChanged
		}
		out = append(out, UsageReceipt{RunID: runID, Step: step, Usage: msg.Usage})
	}
	return out, rows.Err()
}
