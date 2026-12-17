// Package bank reads the reserve balance from a JSON file that stands in for the bank.
// One folder is one package.
package bank

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"
)

// Statement is what the bank says. A struct is like a Python @dataclass.
type Statement struct {
	BalanceCents int64     // the balance in cents, so we never need floats
	AsOf         time.Time // when the bank says this balance was true
}

// File reads statements from the JSON file at Path. Write bank.File{Path: "bank.json"}.
type File struct{ Path string }

// ErrBadStatement means the file was read, but we can't trust what is in it.
// Callers test for it with errors.Is(err, bank.ErrBadStatement), which is
// roughly Python's "except BadStatement".
var ErrBadStatement = errors.New("bad bank statement")

// Statement reads the file again on every call: nothing is cached, so a new
// balance is picked up without a restart.
//
// (f File) plays the role of self. Go has no exceptions: a function returns the
// error as a second value and the caller checks it. When the error isn't nil,
// the Statement is empty and must not be used.
func (f File) Statement(ctx context.Context) (Statement, error) {
	// A context carries "stop now" signals, such as Ctrl+C or a timeout.
	// Reading a small local file can't be interrupted, so we only check first.
	if err := ctx.Err(); err != nil {
		return Statement{}, fmt.Errorf("read bank statement: %w", err)
	}

	data, err := os.ReadFile(f.Path)
	if err != nil {
		// %w keeps the original error inside ours, so errors.Is(err, os.ErrNotExist)
		// still works. Python's version is "raise ... from err".
		return Statement{}, fmt.Errorf("read bank statement: %w", err)
	}

	s, err := parse(data)
	if err != nil {
		// Two %w: the result matches both ErrBadStatement and the detailed cause.
		return Statement{}, fmt.Errorf("parse %s: %w: %w", f.Path, ErrBadStatement, err)
	}
	return s, nil
}

// parse turns the file's bytes into a Statement. A lower-case name is private to
// this package, like a leading underscore in Python (but enforced).
func parse(data []byte) (Statement, error) {
	// First pass: check the field names. A map is a Python dict, and RawMessage
	// leaves each value undecoded. This also rejects broken JSON, including
	// extra text after the closing brace.
	//
	// We check the names ourselves because encoding/json ignores upper and lower
	// case when it fills a struct: "BALANCE_CENTS" would be accepted silently.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return Statement{}, fmt.Errorf("decode JSON: %w", err)
	}
	for name := range fields {
		if name != "balance_cents" && name != "as_of" {
			return Statement{}, fmt.Errorf("unknown field %q", name)
		}
	}

	// Second pass: decode the values. The fields are pointers so that "missing"
	// (or null) stays nil, Go's None. A plain int64 would become 0, and 0 looks
	// like a real balance. The `json:"..."` tags give the names used in the file.
	var raw struct {
		BalanceCents *int64     `json:"balance_cents"`
		AsOf         *time.Time `json:"as_of"`
	}
	// An int64 refuses decimals (100.5), strings ("100") and numbers too big to
	// fit. A time.Time only accepts the RFC 3339 form, 2026-12-15T16:00:00Z.
	if err := json.Unmarshal(data, &raw); err != nil {
		return Statement{}, fmt.Errorf("decode values: %w", err)
	}

	switch { // a switch with no value is an if / elif chain
	case raw.BalanceCents == nil:
		return Statement{}, errors.New("missing field balance_cents")
	case raw.AsOf == nil:
		return Statement{}, errors.New("missing field as_of")
	case *raw.BalanceCents < 0: // * reads the value the pointer points to
		return Statement{}, fmt.Errorf("negative balance %d", *raw.BalanceCents)
	}

	return Statement{BalanceCents: *raw.BalanceCents, AsOf: *raw.AsOf}, nil
}
