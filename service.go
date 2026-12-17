package main

import (
	"context"
	"fmt"
	"time"

	"github.com/Syriacode/stablecoin-reserve-service/bank"
	"github.com/Syriacode/stablecoin-reserve-service/chain"
	"github.com/Syriacode/stablecoin-reserve-service/recon"
)

// These three interfaces are the seams between the parts (G17). Any type with
// the method fits, so main plugs in the real parts and the tests plug in fakes.
// Nobody writes "implements": the compiler checks the shapes where they meet.

// SupplySource says what the chain holds. *chain.Watcher fits.
type SupplySource interface {
	Sync(ctx context.Context) (chain.Supply, error)
}

// ReserveSource says what the bank holds. bank.File fits.
type ReserveSource interface {
	Statement(ctx context.Context) (bank.Statement, error)
}

// Alerter is told about every report. *alert.Alerter fits, and decides itself
// whether anything is worth sending.
type Alerter interface {
	Handle(ctx context.Context, r recon.Report) error
}

// Service connects the parts.
type Service struct {
	supply   SupplySource
	reserves ReserveSource
	alerter  Alerter
	limits   recon.Limits
	now      func() time.Time // a function stored as a value, so tests can fix the clock
}

// Check looks at both sides once and decides.
func (s *Service) Check(ctx context.Context) (recon.Report, error) {
	supply, err := s.supply.Sync(ctx)
	if err != nil {
		// recon.Report{} is an empty report: don't use it when there's an error.
		return recon.Report{}, fmt.Errorf("chain: %w", err) // %w wraps (G10)
	}

	statement, err := s.reserves.Statement(ctx)
	if err != nil {
		return recon.Report{}, fmt.Errorf("bank: %w", err)
	}

	report := recon.Reconcile(recon.Snapshot{
		Block:        supply.Block,
		Minted:       supply.Minted,
		Burned:       supply.Burned,
		TotalSupply:  supply.Total,
		ReserveCents: statement.BalanceCents,
		// s.now is the function, s.now() calls it. time - time is a Duration (G18).
		ReserveAge: s.now().Sub(statement.AsOf),
	}, s.limits)

	// The report is good even if sending the alert failed, so return both.
	// alert's errors already start with "alert:".
	if err := s.alerter.Handle(ctx, report); err != nil {
		return report, err
	}
	return report, nil
}
