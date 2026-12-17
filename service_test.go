package main

import (
	"context"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/Syriacode/stablecoin-reserve-service/bank"
	"github.com/Syriacode/stablecoin-reserve-service/chain"
	"github.com/Syriacode/stablecoin-reserve-service/recon"
)

// Fakes: each has the one method its interface asks for, and returns what the
// test put in it.
type fakeSupply struct {
	supply chain.Supply
	err    error
}

func (f fakeSupply) Sync(context.Context) (chain.Supply, error) { return f.supply, f.err }

type fakeReserves struct {
	statement bank.Statement
	err       error
}

func (f fakeReserves) Statement(context.Context) (bank.Statement, error) { return f.statement, f.err }

// fakeAlerter remembers every report. The pointer receiver lets Handle change it (G14).
type fakeAlerter struct{ got []recon.Report }

func (f *fakeAlerter) Handle(_ context.Context, r recon.Report) error {
	f.got = append(f.got, r) // like list.append, but it returns the new slice
	return nil
}

// The clock every test uses.
var noon = time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

// dollars turns whole dollars into token units.
func dollars(d int64) *big.Int {
	return new(big.Int).Mul(big.NewInt(d), big.NewInt(1_000_000))
}

func supplyOf(minted, burned, total int64) chain.Supply {
	return chain.Supply{Block: 6, Minted: dollars(minted), Burned: dollars(burned), Total: dollars(total)}
}

func testService(supply SupplySource, reserves ReserveSource, alerter Alerter) *Service {
	return &Service{
		supply:   supply,
		reserves: reserves,
		alerter:  alerter,
		limits:   recon.Limits{ToleranceCents: 100, MaxAge: 24 * time.Hour},
		now:      func() time.Time { return noon },
	}
}

func TestCheckUnbackedMint(t *testing.T) {
	alerter := &fakeAlerter{}
	service := testService(
		fakeSupply{supply: supplyOf(1500, 200, 1300)},
		fakeReserves{statement: bank.Statement{BalanceCents: 80_000, AsOf: noon.Add(-time.Hour)}},
		alerter,
	)

	report, err := service.Check(context.Background())
	if err != nil {
		t.Fatal(err) // stop this test: there is no report to look at
	}
	if report.Status != recon.StatusUnder {
		t.Errorf("Status = %q, want UNDER", report.Status)
	}
	if report.Drift.Cmp(dollars(-500)) != 0 {
		t.Errorf("Drift = %s, want -500.000000", recon.FormatUSD(report.Drift))
	}
	if len(alerter.got) != 1 || alerter.got[0].Status != recon.StatusUnder {
		t.Errorf("alerter got %v, want one UNDER report", alerter.got)
	}
}

func TestCheckStaleStatement(t *testing.T) {
	service := testService(
		fakeSupply{supply: supplyOf(1000, 0, 1000)},
		fakeReserves{statement: bank.Statement{BalanceCents: 100_000, AsOf: noon.Add(-25 * time.Hour)}},
		&fakeAlerter{},
	)

	report, err := service.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if report.Status != recon.StatusStale {
		t.Errorf("Status = %q, want STALE", report.Status)
	}
}

func TestCheckWrapsErrors(t *testing.T) {
	tests := []struct {
		name     string
		supply   fakeSupply
		reserves fakeReserves
		want     error
		prefix   string
	}{
		{
			name:   "chain",
			supply: fakeSupply{err: chain.ErrNoContract},
			want:   chain.ErrNoContract,
			prefix: "chain: ",
		},
		{
			name:     "bank",
			supply:   fakeSupply{supply: supplyOf(1000, 0, 1000)},
			reserves: fakeReserves{err: bank.ErrBadStatement},
			want:     bank.ErrBadStatement,
			prefix:   "bank: ",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			alerter := &fakeAlerter{}
			_, err := testService(tc.supply, tc.reserves, alerter).Check(context.Background())

			// errors.Is looks through the wrapping (G10).
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want it to wrap %v", err, tc.want)
			}
			if !strings.HasPrefix(err.Error(), tc.prefix) {
				t.Errorf("err = %q, want prefix %q", err, tc.prefix)
			}
			if len(alerter.got) != 0 {
				t.Errorf("alerter was called %d times, want 0", len(alerter.got))
			}
		})
	}
}
