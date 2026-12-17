package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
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

// unbackedService is day 4: 1,300 tokens and only $800 in the bank.
func unbackedService(alerter Alerter) *Service {
	return testService(
		fakeSupply{supply: supplyOf(1500, 200, 1300)},
		fakeReserves{statement: bank.Statement{BalanceCents: 80_000, AsOf: noon.Add(-time.Hour)}},
		alerter,
	)
}

// getStatus calls the handler directly, with no real server or network.
func getStatus(t *testing.T, s *Service) (int, statusResponse) {
	t.Helper() // failures are reported at the caller's line
	rec := httptest.NewRecorder()
	s.handleStatus(rec, httptest.NewRequest(http.MethodGet, "/status", nil))

	var body statusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("bad JSON %q: %v", rec.Body, err)
	}
	return rec.Code, body
}

func wantUnknown(t *testing.T, s *Service) {
	t.Helper()
	code, body := getStatus(t, s)
	want := statusResponse{Status: "UNKNOWN"}
	if code != http.StatusServiceUnavailable || body != want {
		t.Errorf("got %d %+v, want 503 %+v", code, body, want)
	}
}

func TestStatusBeforeFirstCheck(t *testing.T) {
	wantUnknown(t, unbackedService(&fakeAlerter{}))
}

func TestStatusAfterGoodCheck(t *testing.T) {
	s := unbackedService(&fakeAlerter{})
	if _, err := s.Check(context.Background()); err != nil {
		t.Fatal(err)
	}

	code, body := getStatus(t, s)
	want := statusResponse{
		Status:      "UNDER",
		Block:       6,
		SupplyUSD:   "1300.000000",
		ReservesUSD: "800.000000",
		DriftUSD:    "-500.000000",
		CheckedAt:   "2026-12-15T12:00:00Z",
	}
	// 200 even though the coin is in trouble: the service does know.
	if code != http.StatusOK || body != want {
		t.Errorf("got %d %+v, want 200 %+v", code, body, want)
	}
}

func TestStatusAfterFailedCheck(t *testing.T) {
	s := unbackedService(&fakeAlerter{})
	if _, err := s.Check(context.Background()); err != nil {
		t.Fatal(err)
	}

	s.supply = fakeSupply{err: chain.ErrNoContract} // the node "breaks"
	if _, err := s.Check(context.Background()); err == nil {
		t.Fatal("Check succeeded, want an error")
	}
	wantUnknown(t, s) // the old UNDER report must not be served
}

// With go test -race, this fails if a shared field is touched without the lock.
func TestCheckAndStatusConcurrently(t *testing.T) {
	s := unbackedService(&fakeAlerter{})

	var wg sync.WaitGroup // counts goroutines that haven't finished
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 200 { // 200 times, like Python's for _ in range(200)
			if _, err := s.Check(context.Background()); err != nil {
				t.Error(err) // t.Fatal isn't allowed outside the test's goroutine
			}
		}
	}()
	go func() {
		defer wg.Done()
		for range 200 {
			s.handleStatus(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/status", nil))
		}
	}()
	wg.Wait()
}

func TestRunStopsAfterCancel(t *testing.T) {
	log.SetOutput(io.Discard) // Run logs every check: keep the test output short
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	alerter := &fakeAlerter{}
	s := unbackedService(alerter)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		s.Run(ctx, 10*time.Millisecond)
		close(done)
	}()

	time.Sleep(50 * time.Millisecond)
	cancel()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	// Safe to read now: Run has ended, so nothing writes to the fake any more.
	if len(alerter.got) == 0 {
		t.Error("Run never checked")
	}
}
