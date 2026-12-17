// Command stablecoin-reserve-service compares a token's supply with a bank balance.
// This file is the wiring: it reads the flags, builds the real parts and plugs
// them into the Service.
package main

import (
	"context"
	"errors"
	"flag" // command-line options, like Python's argparse
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient"

	"github.com/Syriacode/stablecoin-reserve-service/alert"
	"github.com/Syriacode/stablecoin-reserve-service/bank"
	"github.com/Syriacode/stablecoin-reserve-service/chain"
	"github.com/Syriacode/stablecoin-reserve-service/recon"
)

// checkTimeout stops a hanging node or webhook from hanging the program.
const checkTimeout = 10 * time.Second

func main() {
	// Declare and check in one line: err exists only inside this if.
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run does the work. It returns an error instead of exiting, so that the
// deferred cleanup below still happens (os.Exit would skip it).
func run() error {
	// Each flag function returns a pointer (G14): the value is filled in later,
	// by flag.Parse, so we read it with *name.
	rpc := flag.String("rpc", "http://127.0.0.1:8545", "node URL")
	token := flag.String("token", "", "token contract address (required)")
	startBlock := flag.Uint64("start-block", 0, "first block to read events from")
	bankPath := flag.String("bank", "bank.json", "bank statement file")
	toleranceCents := flag.Int64("tolerance-cents", 100, "drift we accept, in cents")
	maxAge := flag.Duration("max-age", 24*time.Hour, "an older bank statement is STALE")
	webhook := flag.String("webhook", "", "URL to POST alerts to (empty: write them to the log)")
	once := flag.Bool("once", false, "check once and exit")
	flag.Parse()

	if !common.IsHexAddress(*token) {
		return fmt.Errorf("--token is required and must be a hex address, got %q", *token)
	}
	if !*once {
		return errors.New("always-on mode isn't built yet (Step 4): use --once")
	}

	client, err := ethclient.Dial(*rpc)
	if err != nil {
		return fmt.Errorf("chain: connect: %w", err)
	}
	defer client.Close() // runs when run returns, like leaving a "with" block (G20)

	// A variable of an interface type can hold either notifier (G17).
	var notifier alert.Notifier = alert.Log{}
	if *webhook != "" {
		notifier = alert.Webhook{URL: *webhook, Client: &http.Client{Timeout: checkTimeout}}
	}

	// & makes a pointer to the new Service, because Check has a *Service receiver.
	service := &Service{
		supply:   chain.NewWatcher(client, common.HexToAddress(*token), *startBlock),
		reserves: bank.File{Path: *bankPath},
		alerter:  alert.New(notifier),
		limits:   recon.Limits{ToleranceCents: *toleranceCents, MaxAge: *maxAge},
		now:      time.Now, // no parentheses: we store the function itself
	}

	// The context expires after 10 seconds (G19). cancel frees its timer.
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()

	report, err := service.Check(ctx)
	if err != nil {
		return err
	}
	fmt.Println(report) // calls report.String()
	if report.Status != recon.StatusOK {
		return fmt.Errorf("status is %s, not OK", report.Status)
	}
	return nil
}
