package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/Syriacode/stablecoin-reserve-service/bank"
	"github.com/Syriacode/stablecoin-reserve-service/chain"
	"github.com/Syriacode/stablecoin-reserve-service/recon"
)

// checkTimeout stops a hanging node or webhook from hanging one check.
const checkTimeout = 10 * time.Second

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

// Service connects the parts. Call Check from one goroutine at a time in real
// use (Run does): the watcher and the alerter have no locks of their own.
type Service struct {
	supply   SupplySource
	reserves ReserveSource
	alerter  Alerter
	limits   recon.Limits
	now      func() time.Time // a function stored as a value, so tests can fix the clock

	// mu guards the three fields below it (G24). The check loop writes them
	// while web requests read them. Its zero value is an unlocked mutex (G5).
	mu        sync.Mutex
	latest    recon.Report // the last good report
	checkedAt time.Time    // when it was made; zero means never
	lastErr   error        // why the last check failed, or nil
}

// Check looks at both sides once and decides.
func (s *Service) Check(ctx context.Context) (recon.Report, error) {
	supply, err := s.supply.Sync(ctx)
	if err != nil {
		// recon.Report{} is an empty report: don't use it when there's an error.
		return recon.Report{}, s.fail(fmt.Errorf("chain: %w", err)) // %w wraps (G10)
	}

	statement, err := s.reserves.Statement(ctx)
	if err != nil {
		return recon.Report{}, s.fail(fmt.Errorf("bank: %w", err))
	}

	// s.now is the function, s.now() calls it.
	now := s.now()
	report := recon.Reconcile(recon.Snapshot{
		Block:        supply.Block,
		Minted:       supply.Minted,
		Burned:       supply.Burned,
		TotalSupply:  supply.Total,
		ReserveCents: statement.BalanceCents,
		ReserveAge:   now.Sub(statement.AsOf), // time - time is a Duration (G18)
	}, s.limits)

	// Lock only around the assignments, never around a network call: a slow
	// node would otherwise freeze /status.
	s.mu.Lock()
	s.latest = report
	s.checkedAt = now
	s.lastErr = nil
	s.mu.Unlock()

	// The report is good even if sending the alert failed, so return both.
	// alert's errors already start with "alert:".
	if err := s.alerter.Handle(ctx, report); err != nil {
		return report, err
	}
	return report, nil
}

// fail remembers that a check failed, and hands the error back.
func (s *Service) fail(err error) error {
	s.mu.Lock()
	defer s.mu.Unlock() // unlocks when fail returns (G20)
	s.lastErr = err
	return err
}

// Run checks now and then every interval, until ctx is cancelled.
func (s *Service) Run(ctx context.Context, every time.Duration) {
	ticker := time.NewTicker(every) // ticker.C is a channel that delivers ticks (G22)
	defer ticker.Stop()

	for { // "for" with no condition is "while True"
		checkCtx, cancel := context.WithTimeout(ctx, checkTimeout) // G19
		report, err := s.Check(checkCtx)
		cancel() // not deferred: a defer would wait until Run returns

		if ctx.Err() != nil {
			return // stopped in the middle of a check: that isn't a failure
		}
		if report.Status != "" {
			log.Print(report)
		}
		if err != nil {
			log.Printf("check failed: %v", err)
		}

		// Sleep until one of the two channels has something (G23).
		select {
		case <-ctx.Done(): // Ctrl+C
			return
		case <-ticker.C: // time for the next check
		}
	}
}

// statusResponse is the JSON of /status. The amounts are strings, because
// JavaScript would turn JSON numbers into floats.
type statusResponse struct {
	Status      string `json:"status"`
	Block       uint64 `json:"block,omitempty"` // omitempty: leave out a zero value
	SupplyUSD   string `json:"supply_usd,omitempty"`
	ReservesUSD string `json:"reserves_usd,omitempty"`
	DriftUSD    string `json:"drift_usd,omitempty"`
	CheckedAt   string `json:"checked_at,omitempty"`
}

// handleStatus answers GET /status. The server runs each request in its own
// goroutine (G21).
func (s *Service) handleStatus(w http.ResponseWriter, _ *http.Request) {
	// Copy under the lock, then unlock: writing to a slow reader must not
	// block the check loop.
	s.mu.Lock()
	report, checkedAt, lastErr := s.latest, s.checkedAt, s.lastErr
	s.mu.Unlock()

	// Fail closed: without a successful last check, we don't know.
	code := http.StatusServiceUnavailable // 503
	body := statusResponse{Status: "UNKNOWN"}
	if !checkedAt.IsZero() && lastErr == nil {
		code = http.StatusOK
		body = statusResponse{
			Status:      string(report.Status),
			Block:       report.Block,
			SupplyUSD:   recon.FormatUSD(report.Supply),
			ReservesUSD: recon.FormatUSD(report.Reserves),
			DriftUSD:    recon.FormatUSD(report.Drift),
			CheckedAt:   checkedAt.UTC().Format(time.RFC3339),
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	// An error here means the reader went away: there is nobody to tell.
	_ = json.NewEncoder(w).Encode(body)
}
