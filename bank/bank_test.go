package bank

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// write puts content in a new file and returns its path. t.TempDir is like
// pytest's tmp_path: Go deletes the folder when the test ends.
func write(t *testing.T, content string) string {
	t.Helper() // report failures at the caller's line, not here
	path := filepath.Join(t.TempDir(), "bank.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestStatementGoodFile(t *testing.T) {
	// Backticks make a raw string, so the quotes inside need no escaping.
	path := write(t, `{"balance_cents": 100000, "as_of": "2026-12-15T16:00:00Z"}`)

	got, err := File{Path: path}.Statement(context.Background())
	if err != nil {
		t.Fatalf("Statement: %v", err)
	}
	if got.BalanceCents != 100000 {
		t.Errorf("BalanceCents = %d, want 100000", got.BalanceCents)
	}
	// Compare times with Equal, not ==, which also compares time zone details.
	want := time.Date(2026, 12, 15, 16, 0, 0, 0, time.UTC)
	if !got.AsOf.Equal(want) {
		t.Errorf("AsOf = %v, want %v", got.AsOf, want)
	}
}

// A balance of 0 that is written in the file is valid. Only a missing one is not.
func TestStatementZeroBalance(t *testing.T) {
	path := write(t, `{"balance_cents": 0, "as_of": "2026-12-15T16:00:00Z"}`)

	got, err := File{Path: path}.Statement(context.Background())
	if err != nil {
		t.Fatalf("Statement: %v", err)
	}
	if got.BalanceCents != 0 {
		t.Errorf("BalanceCents = %d, want 0", got.BalanceCents)
	}
}

func TestStatementReadsFileEveryCall(t *testing.T) {
	path := write(t, `{"balance_cents": 1, "as_of": "2026-12-15T16:00:00Z"}`)
	f := File{Path: path}
	if _, err := f.Statement(context.Background()); err != nil {
		t.Fatalf("first Statement: %v", err)
	}

	next := `{"balance_cents": 2, "as_of": "2026-12-15T17:00:00Z"}`
	if err := os.WriteFile(path, []byte(next), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := f.Statement(context.Background())
	if err != nil {
		t.Fatalf("second Statement: %v", err)
	}
	if got.BalanceCents != 2 {
		t.Errorf("BalanceCents = %d, want 2", got.BalanceCents)
	}
}

// Table-driven: one row per bad file, like pytest's parametrize.
func TestStatementBadFile(t *testing.T) {
	const asOf = `"as_of": "2026-12-15T16:00:00Z"`
	tests := []struct {
		name    string
		content string
	}{
		{"missing balance", `{` + asOf + `}`},
		{"missing as_of", `{"balance_cents": 100}`},
		{"empty object", `{}`},
		{"null balance", `{"balance_cents": null, ` + asOf + `}`},
		{"null as_of", `{"balance_cents": 100, "as_of": null}`},
		{"top-level null", `null`},
		{"unknown field", `{"balance_cents": 100, ` + asOf + `, "currency": "USD"}`},
		{"wrong case field", `{"BALANCE_CENTS": 100, ` + asOf + `}`},
		{"decimal number", `{"balance_cents": 100.5, ` + asOf + `}`},
		{"decimal with zero", `{"balance_cents": 100.0, ` + asOf + `}`},
		{"number as string", `{"balance_cents": "100", ` + asOf + `}`},
		{"too big for int64", `{"balance_cents": 9223372036854775808, ` + asOf + `}`},
		{"negative balance", `{"balance_cents": -1, ` + asOf + `}`},
		{"bad time", `{"balance_cents": 100, "as_of": "yesterday"}`},
		{"broken JSON", `{"balance_cents": 100,`},
		{"trailing text", `{"balance_cents": 100, ` + asOf + `} x`},
		{"not an object", `[1, 2]`},
		{"empty file", ``},
	}

	for _, tt := range tests {
		// t.Run makes each row its own named test.
		t.Run(tt.name, func(t *testing.T) {
			got, err := File{Path: write(t, tt.content)}.Statement(context.Background())
			if !errors.Is(err, ErrBadStatement) {
				t.Errorf("err = %v, want ErrBadStatement", err)
			}
			if got != (Statement{}) {
				t.Errorf("Statement = %+v, want empty", got)
			}
		})
	}
}

func TestStatementMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nope.json")

	_, err := File{Path: path}.Statement(context.Background())
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("err = %v, want os.ErrNotExist", err)
	}
	if errors.Is(err, ErrBadStatement) {
		t.Errorf("err = %v, a missing file is not a bad statement", err)
	}
}

func TestStatementCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := File{Path: "unused.json"}.Statement(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}
