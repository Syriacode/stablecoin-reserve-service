// Command stablecoin-reserve-service compares a token's supply with a bank balance.
// This file is the wiring: it reads the flags, builds the real parts and plugs
// them into the Service.
package main

import (
	"context"
	"errors"
	"flag" // command-line options, like Python's argparse
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient"

	"github.com/Syriacode/stablecoin-reserve-service/alert"
	"github.com/Syriacode/stablecoin-reserve-service/bank"
	"github.com/Syriacode/stablecoin-reserve-service/chain"
	"github.com/Syriacode/stablecoin-reserve-service/recon"
)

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
	every := flag.Duration("every", 2*time.Second, "time between checks")
	addr := flag.String("addr", "127.0.0.1:8090", "address of the status API")
	flag.Parse()

	if !common.IsHexAddress(*token) {
		return fmt.Errorf("--token is required and must be a hex address, got %q", *token)
	}
	if *every <= 0 { // time.NewTicker would crash on this
		return fmt.Errorf("--every must be more than 0, got %s", *every)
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

	if *once {
		return checkOnce(service)
	}
	return serve(service, *every, *addr)
}

// checkOnce runs one check, and returns an error unless the status is OK.
func checkOnce(service *Service) error {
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

// serve runs the check loop and the status API together, until Ctrl+C.
func serve(service *Service, every time.Duration, addr string) error {
	// ctx is cancelled on Ctrl+C. Calling stop cancels it too.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	mux := http.NewServeMux() // maps request paths to functions
	mux.HandleFunc("GET /status", service.handleStatus)
	server := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}

	// "go" starts a function in the background and carries on (G21).
	done := make(chan struct{}) // a channel used only as a signal (G22)
	go func() {
		service.Run(ctx, every)
		close(done) // tells whoever waits on done that the loop has ended
	}()
	go func() {
		<-ctx.Done() // wait for Ctrl+C
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			log.Printf("close status API: %v", err)
		}
	}()

	log.Printf("status API on http://%s/status", addr)
	// ListenAndServe waits here until the server is closed or can't start.
	if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		stop()
		<-done
		return fmt.Errorf("status API: %w", err)
	}
	<-done
	log.Print("stopped")
	return nil
}
