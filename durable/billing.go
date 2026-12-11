package durable

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strings"
)

const billingSchema = `
CREATE TABLE IF NOT EXISTS gopi_billing_receipts(provider TEXT NOT NULL,account TEXT NOT NULL,receipt_id TEXT NOT NULL,run_id TEXT NOT NULL,step INTEGER NOT NULL,micro_usd BIGINT NOT NULL,evidence TEXT NOT NULL,recorded BIGINT NOT NULL,PRIMARY KEY(provider,account,receipt_id));
CREATE INDEX IF NOT EXISTS gopi_billing_run ON gopi_billing_receipts(run_id,step);
`

// BillingReceipt is a host-verified external provider charge, not an
// estimate. Account is an opaque scope identifier, never a credential.
// Evidence is a non-secret invoice line or reconciliation reference.
type BillingReceipt struct {
	Provider, Account, ReceiptID, RunID string
	Step                                int
	MicroUSD                            int64
	Evidence                            string
}

// RecordBillingReceipt records actual host-verified charges idempotently,
// even when a model request is still in the unknown/started state. A receipt
// cannot be reassigned to another run or amount. The host owns verification.
func (s *Store) RecordBillingReceipt(ctx context.Context, r BillingReceipt) error {
	for _, v := range []string{r.Provider, r.Account, r.ReceiptID, r.RunID, r.Evidence} {
		if strings.TrimSpace(v) == "" || len(v) > 4096 {
			return ErrChanged
		}
	}
	if r.Step < 0 || r.MicroUSD < 0 {
		return ErrChanged
	}
	return s.taskTx(ctx, func(tx *sql.Tx) error {
		var state string
		if e := tx.QueryRowContext(ctx, s.q("SELECT state FROM gopi_model_steps WHERE run_id=? AND step=?"), r.RunID, r.Step).Scan(&state); e != nil {
			return e
		}
		now, e := s.now(ctx, tx)
		if e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, s.q("INSERT INTO gopi_billing_receipts(provider,account,receipt_id,run_id,step,micro_usd,evidence,recorded) VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(provider,account,receipt_id) DO NOTHING"), r.Provider, r.Account, r.ReceiptID, r.RunID, r.Step, r.MicroUSD, r.Evidence, now)
		if e != nil {
			return e
		}
		var saved BillingReceipt
		saved.Provider = r.Provider
		saved.Account = r.Account
		saved.ReceiptID = r.ReceiptID
		e = tx.QueryRowContext(ctx, s.q("SELECT run_id,step,micro_usd,evidence FROM gopi_billing_receipts WHERE provider=? AND account=? AND receipt_id=?"), r.Provider, r.Account, r.ReceiptID).Scan(&saved.RunID, &saved.Step, &saved.MicroUSD, &saved.Evidence)
		if e != nil {
			return e
		}
		if saved != r {
			return ErrChanged
		}
		return nil
	})
}
func (s *Store) BillingReceipts(ctx context.Context, id string) ([]BillingReceipt, error) {
	if id == "" {
		return nil, errors.New("run ID required")
	}
	rows, e := s.db.QueryContext(ctx, s.q("SELECT provider,account,receipt_id,run_id,step,micro_usd,evidence FROM gopi_billing_receipts WHERE run_id=? ORDER BY step,provider,account,receipt_id"), id)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []BillingReceipt
	for rows.Next() {
		var r BillingReceipt
		if e = rows.Scan(&r.Provider, &r.Account, &r.ReceiptID, &r.RunID, &r.Step, &r.MicroUSD, &r.Evidence); e != nil {
			return nil, e
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ChargeAudit reports observed model attempts and externally recorded
// charges for one run. MissingReceipts and UnknownModelSteps are independent:
// a charged but unknown model result is not a successful checkpoint.
type ChargeAudit struct {
	ModelSteps        int
	UnknownModelSteps []int
	MissingReceipts   []int
	ReceiptCount      int
	RecordedMicroUSD  int64
}

// AuditCharges reads one transactionally consistent ledger snapshot.
// It cannot establish invoice completeness: providers may deliver additional
// receipts later. The caller must independently verify invoice scope.
func (s *Store) AuditCharges(ctx context.Context, runID string) (ChargeAudit, error) {
	var out ChargeAudit
	if strings.TrimSpace(runID) == "" {
		return out, ErrChanged
	}
	err := s.taskTx(ctx, func(tx *sql.Tx) error {
		// Use one joined statement for the receipt snapshot even on PostgreSQL READ COMMITTED.
		var binding string
		if e := tx.QueryRowContext(ctx, s.q("SELECT binding FROM gopi_runs WHERE id=?"), runID).Scan(&binding); e != nil {
			return e
		}
		rows, e := tx.QueryContext(ctx, s.q("SELECT m.step,m.state,r.receipt_id,r.micro_usd FROM gopi_model_steps m LEFT JOIN gopi_billing_receipts r ON r.run_id=m.run_id AND r.step=m.step WHERE m.run_id=? ORDER BY m.step,r.provider,r.account,r.receipt_id"), runID)
		if e != nil {
			return e
		}
		defer rows.Close()
		last := -1
		for rows.Next() {
			var step int
			var state string
			var id sql.NullString
			var charge sql.NullInt64
			if e = rows.Scan(&step, &state, &id, &charge); e != nil {
				return e
			}
			if step != last {
				out.ModelSteps++
				last = step
				if state != "done" {
					out.UnknownModelSteps = append(out.UnknownModelSteps, step)
				}
				if !id.Valid {
					out.MissingReceipts = append(out.MissingReceipts, step)
				}
			}
			if id.Valid {
				if !charge.Valid || charge.Int64 < 0 || charge.Int64 > math.MaxInt64-out.RecordedMicroUSD {
					return ErrChanged
				}
				out.ReceiptCount++
				out.RecordedMicroUSD += charge.Int64
			}
		}
		return rows.Err()
	})
	if err != nil {
		return ChargeAudit{}, err
	}
	return out, nil
}
