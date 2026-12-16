package recon

import (
	"math/big"
	"testing"
	"time"
)

// dollars turns whole dollars into token units. It doesn't use CentsToUnits, so a
// bug there can't also change what the tests expect.
func dollars(d int64) *big.Int {
	return new(big.Int).Mul(big.NewInt(d), big.NewInt(1_000_000))
}

// A test is a function named TestX that takes *testing.T (G13).
func TestReconcile(t *testing.T) {
	lim := Limits{ToleranceCents: 100, MaxAge: 24 * time.Hour}
	fresh, old := time.Hour, 25*time.Hour

	// snap builds a Snapshot from whole dollars. A function stored in a variable
	// is like a nested def in Python.
	snap := func(minted, burned, supply, cents int64, age time.Duration) Snapshot {
		return Snapshot{
			Block:  6,
			Minted: dollars(minted), Burned: dollars(burned), TotalSupply: dollars(supply),
			ReserveCents: cents, ReserveAge: age,
		}
	}

	// A list of rows whose type has no name: []struct{fields}{rows}.
	// It's the Go version of pytest's parametrize (G11, G13).
	tests := []struct {
		name       string
		snap       Snapshot
		wantStatus Status
		wantDrift  *big.Int // in token units
	}{
		{"day 1 backed", snap(1000, 0, 1000, 100_000, fresh), StatusOK, dollars(0)},
		{"day 2 burn before wire", snap(1000, 200, 800, 100_000, fresh), StatusOver, dollars(200)},
		{"day 3 wire sent", snap(1000, 200, 800, 80_000, fresh), StatusOK, dollars(0)},
		{"day 4 unbacked mint", snap(1500, 200, 1300, 80_000, fresh), StatusUnder, dollars(-500)},
		{"exactly at tolerance", snap(1000, 0, 1000, 99_900, fresh), StatusOK, big.NewInt(-1_000_000)},
		{"one cent past tolerance", snap(1000, 0, 1000, 99_899, fresh), StatusUnder, big.NewInt(-1_010_000)},
		{"stale statement", snap(1000, 0, 1000, 100_000, old), StatusStale, dollars(0)},
		{"missed events", snap(500, 0, 1000, 100_000, fresh), StatusMismatch, dollars(0)},
		{"mismatch wins over stale", snap(500, 0, 1000, 100_000, old), StatusMismatch, dollars(0)},
	}

	// _ throws away the index (G11). t.Run makes each row its own subtest.
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Reconcile(tc.snap, lim)

			// t.Errorf reports the failure and carries on.
			if got.Status != tc.wantStatus {
				t.Errorf("Status = %q, want %q", got.Status, tc.wantStatus)
			}

			switch {
			case got.Drift == nil: // calling Cmp on nil would crash
				t.Errorf("Drift = nil, want %s", FormatUSD(tc.wantDrift))
			case got.Drift.Cmp(tc.wantDrift) != 0: // never != on *big.Int (G15)
				t.Errorf("Drift = %s, want %s", FormatUSD(got.Drift), FormatUSD(tc.wantDrift))
			}
		})
	}
}

func TestCentsToUnits(t *testing.T) {
	tests := []struct {
		cents int64
		want  int64 // small enough here to fit in an int64
	}{
		{0, 0},
		{1, 10_000},
		{100_000, 1_000_000_000},
		{-1, -10_000},
	}

	for _, tc := range tests {
		if got := CentsToUnits(tc.cents); got.Cmp(big.NewInt(tc.want)) != 0 {
			t.Errorf("CentsToUnits(%d) = %s, want %d", tc.cents, got, tc.want)
		}
	}
}

func TestFormatUSD(t *testing.T) {
	tests := []struct {
		units *big.Int
		want  string
	}{
		{big.NewInt(0), "0.000000"},
		{big.NewInt(1), "0.000001"},
		{big.NewInt(-10_000), "-0.010000"},
		{dollars(-500), "-500.000000"},
		{dollars(1300), "1300.000000"},
		{nil, "<nil>"},
	}

	for _, tc := range tests {
		if got := FormatUSD(tc.units); got != tc.want {
			t.Errorf("FormatUSD(%v) = %q, want %q", tc.units, got, tc.want)
		}
	}
}
