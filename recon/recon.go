// Package recon decides whether the tokens are backed. It's pure math: no network, no files, no clock.
// One folder is one package (G2).
package recon

import (
	"fmt"
	"math/big" // integers of any size, like Python's int (G15)
	"time"
)

// Status is a named string type, and the constants below are its allowed values.
// This is Go's enum, like Python's class Status(str, Enum) (G7).
type Status string

// Names start with a capital, so other packages can use them (G3).
const (
	StatusOK       Status = "OK"
	StatusMismatch Status = "MISMATCH"
	StatusStale    Status = "STALE"
	StatusUnder    Status = "UNDER"
	StatusOver     Status = "OVER"
)

// Snapshot is everything we know at one moment.
type Snapshot struct {
	Block        uint64        // the block all three token numbers were read at
	Minted       *big.Int      // sum of all mint events, in token units
	Burned       *big.Int      // sum of all burn events, in token units
	TotalSupply  *big.Int      // what the contract itself says
	ReserveCents int64         // the bank balance, in cents
	ReserveAge   time.Duration // how old the bank statement is
}

// Limits says how strict the check is. A struct is like a Python @dataclass (G6).
type Limits struct {
	ToleranceCents int64         // drift we accept, either way
	MaxAge         time.Duration // an older bank statement is STALE (G18)
}

// Report is the answer. The amounts are pointers to big.Int (G14), so an empty
// Report has nil there: Go's None.
type Report struct {
	Status     Status
	Block      uint64
	FromEvents *big.Int // minted - burned
	Supply     *big.Int // totalSupply()
	Reserves   *big.Int // the bank balance, in token units
	Drift      *big.Int // Reserves - Supply
}

// The bank counts cents (2 decimals), the token counts units (6 decimals).
const (
	unitsPerCent   = 10_000    // _ is only for readability, as in Python
	unitsPerDollar = 1_000_000 // used for printing
)

// CentsToUnits converts bank cents to token units. It's the only place that does.
func CentsToUnits(cents int64) *big.Int {
	// big.Int has no * operator: Mul fills a new, empty number and returns it (G15).
	return new(big.Int).Mul(big.NewInt(cents), big.NewInt(unitsPerCent))
}

// FormatUSD writes token units as dollars with 6 decimals, without using floats.
func FormatUSD(units *big.Int) string {
	if units == nil { // using a nil pointer would crash the program (G14)
		return "<nil>"
	}

	sign := "" // := declares a variable and guesses its type (G4)
	if units.Sign() < 0 {
		sign = "-"
	}

	// Split |units| into dollars and the rest, like Python's divmod.
	// A function can return two values (G8).
	abs := new(big.Int).Abs(units)
	dollars, rest := new(big.Int).QuoRem(abs, big.NewInt(unitsPerDollar), new(big.Int))

	// %06d pads with zeros to 6 digits, like f"{rest:06d}".
	return fmt.Sprintf("%s%d.%06d", sign, dollars, rest)
}

// String is a method on Report: (r Report) plays the role of self (G12).
// fmt calls it when you print a Report, like Python's __str__.
func (r Report) String() string {
	return fmt.Sprintf("%s block=%d supply=%s events=%s reserves=%s drift=%s",
		r.Status, r.Block,
		FormatUSD(r.Supply), FormatUSD(r.FromEvents), FormatUSD(r.Reserves), FormatUSD(r.Drift))
}

// Reconcile decides whether the tokens are backed. It only does math: no network, no clock.
func Reconcile(s Snapshot, lim Limits) Report {
	fromEvents := new(big.Int).Sub(s.Minted, s.Burned)
	reserves := CentsToUnits(s.ReserveCents)
	drift := new(big.Int).Sub(reserves, s.TotalSupply)

	var status Status
	switch {
	case fromEvents.Cmp(s.TotalSupply) != 0:
		status = StatusMismatch // we can't trust our own supply number
	case s.ReserveAge > lim.MaxAge:
		status = StatusStale // we can't trust the bank number
	case drift.CmpAbs(CentsToUnits(lim.ToleranceCents)) <= 0:
		status = StatusOK
	case drift.Sign() < 0:
		status = StatusUnder
	default:
		status = StatusOver
	}

	return Report{
		Status: status, Block: s.Block, FromEvents: fromEvents,
		Supply: s.TotalSupply, Reserves: reserves, Drift: drift,
	}
}
