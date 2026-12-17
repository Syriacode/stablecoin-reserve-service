// Package alert tells a human when the reconciliation status changes.
package alert

import (
	"bytes"
	"context" // carries cancellation and deadlines down a chain of calls
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"

	"github.com/Syriacode/stablecoin-reserve-service/recon"
)

// Notifier is anything that can deliver a message. An interface is like a Python
// typing.Protocol: a type satisfies it just by having the method, without saying so.
type Notifier interface {
	Notify(ctx context.Context, text string) error
}

// Alerter remembers the last status it sent, so a problem that lasts for hours
// produces one message and not one per check.
// Its fields start with a lower-case letter, so only this package can see them.
// It has no lock: call Handle from one goroutine at a time.
type Alerter struct {
	notifier Notifier
	lastSent recon.Status
}

// New returns a pointer (*Alerter), so that Handle changes this object and not a copy.
func New(n Notifier) *Alerter {
	// We assume all is well before the first report: a first OK sends nothing.
	return &Alerter{notifier: n, lastSent: recon.StatusOK}
}

// Handle sends a message if r's status differs from the last one sent.
func (a *Alerter) Handle(ctx context.Context, r recon.Report) error {
	if r.Status == a.lastSent {
		return nil // nil means "no error"
	}

	prefix := "ALERT "
	if r.Status == recon.StatusOK {
		prefix = "RECOVERED "
	}

	// Go returns errors as values instead of raising them.
	// %w keeps the original error inside, like Python's "raise ... from err".
	if err := a.notifier.Notify(ctx, prefix+r.String()); err != nil {
		return fmt.Errorf("alert: notify %s: %w", r.Status, err)
	}

	// Only reached when the send worked, so a failed send is tried again next time.
	a.lastSent = r.Status
	return nil
}

// Log is a Notifier that writes the message to the program's log.
type Log struct{}

// Notify prints the text. Printing can't fail in a way we care about, so it returns nil.
func (Log) Notify(_ context.Context, text string) error { // _ marks an unused argument
	log.Print(text)
	return nil
}

// Webhook is a Notifier that POSTs {"text": "..."} to a URL (the Slack format).
type Webhook struct {
	URL    string
	Client *http.Client // nil means http.DefaultClient
}

// Notify sends the text. Any answer that isn't 2xx is an error.
// A webhook URL usually holds a secret token, so no error here includes the URL.
func (w Webhook) Notify(ctx context.Context, text string) error {
	// The `json:"text"` tag names the key in the JSON, like a Pydantic field alias.
	body, err := json.Marshal(struct {
		Text string `json:"text"`
	}{Text: text})
	if err != nil {
		return fmt.Errorf("webhook: encode: %w", err)
	}

	// The request carries ctx, so cancelling ctx also stops the HTTP call.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.URL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("webhook: build request: %w", withoutURL(err))
	}
	req.Header.Set("Content-Type", "application/json")

	base := w.Client
	if base == nil {
		base = http.DefaultClient
	}
	// By default Go follows redirects, and after a 302 it sends a GET without our
	// message: a 200 from there would look like success. So we copy the client
	// (*base is the value behind the pointer) and tell the copy not to follow.
	client := *base
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("webhook: post: %w", withoutURL(err))
	}
	// defer runs when the function returns, like leaving a Python "with" block.
	defer resp.Body.Close()
	// Reading the rest of the answer lets Go reuse the connection. The limit stops
	// a huge answer, and a failure here doesn't matter: we only need the status.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("webhook: unexpected status %s", resp.Status)
	}
	return nil
}

// withoutURL takes the cause out of a *url.Error, whose message repeats the URL.
func withoutURL(err error) error {
	var urlErr *url.Error
	// errors.As is like "except url.Error as urlErr": it looks for that error type.
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}
