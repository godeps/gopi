// Package telemetry separates durable logical usage from provider billing.
// No exporter, global meter, or network connection is started implicitly.
package telemetry

import (
	"errors"
	"github.com/godeps/gopi"
	"math/big"
)

// Price contains USD microdollars per million tokens, supplied by the host
// for the pinned model and pricing revision. Prices must be nonnegative.
type Price struct {
	Input, Output, CacheRead, CacheWrite int64
}
type Estimate struct {
	MicroUSD                  int64
	ReportedSteps, TotalSteps int
	Complete                  bool
}

// Cost estimates logical usage, including reconciled/replayed responses only
// once when supplied from the durable ledger. It is not a provider invoice.
// Integer arithmetic rounds the total to the nearest microdollar.
func Cost(u gopi.UsageSummary, totalSteps int, p Price) (Estimate, error) {
	out := Estimate{ReportedSteps: u.ReportedSteps, TotalSteps: totalSteps}
	if totalSteps < 0 || u.ReportedSteps < 0 || u.ReportedSteps > totalSteps {
		return out, errors.New("invalid usage coverage")
	}
	sum := new(big.Int)
	for _, v := range [][2]int64{{u.InputTokens, p.Input}, {u.OutputTokens, p.Output}, {u.CacheReadTokens, p.CacheRead}, {u.CacheWriteTokens, p.CacheWrite}} {
		if v[0] < 0 || v[1] < 0 {
			return out, errors.New("negative token count or price")
		}
		sum.Add(sum, new(big.Int).Mul(big.NewInt(v[0]), big.NewInt(v[1])))
	}
	sum.Add(sum, big.NewInt(500000))
	sum.Quo(sum, big.NewInt(1000000))
	if !sum.IsInt64() {
		return out, errors.New("cost estimate overflow")
	}
	out.MicroUSD = sum.Int64()
	out.Complete = totalSteps == u.ReportedSteps
	return out, nil
}
