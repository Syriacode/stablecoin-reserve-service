package alert

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest" // a real HTTP server on localhost, for tests
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Syriacode/stablecoin-reserve-service/recon"
)

// fake is a Notifier that records messages instead of sending them.
type fake struct {
	sent []string // a slice is like a Python list
	err  error    // if set, Notify fails with it
}

func (f *fake) Notify(_ context.Context, text string) error {
	if f.err != nil {
		return f.err
	}
	f.sent = append(f.sent, text)
	return nil
}

func report(s recon.Status) recon.Report { return recon.Report{Status: s, Block: 7} }

func TestHandleSendsOnlyOnChange(t *testing.T) {
	f := &fake{}
	a := New(f)
	const ok, under, stale = recon.StatusOK, recon.StatusUnder, recon.StatusStale
	for _, s := range []recon.Status{ok, ok, under, under, under, stale, ok, ok} {
		if err := a.Handle(context.Background(), report(s)); err != nil {
			t.Fatalf("Handle(%s): %v", s, err)
		}
	}
	want := []string{
		"ALERT " + report(under).String(),
		"ALERT " + report(stale).String(),
		"RECOVERED " + report(ok).String(),
	}
	if !slices.Equal(f.sent, want) {
		t.Errorf("sent %q, want %q", f.sent, want)
	}
}

func TestHandleRetriesFailedSend(t *testing.T) {
	down := errors.New("down")
	f := &fake{err: down}
	a := New(f)
	r := report(recon.StatusUnder)

	// errors.Is looks through the %w wrapping for the original error.
	if err := a.Handle(context.Background(), r); !errors.Is(err, down) {
		t.Fatalf("got %v, want it to wrap %v", err, down)
	}

	f.err = nil
	for range 2 { // the retry sends, the call after it stays quiet
		if err := a.Handle(context.Background(), r); err != nil {
			t.Fatal(err)
		}
	}
	if want := []string{"ALERT " + r.String()}; !slices.Equal(f.sent, want) {
		t.Errorf("sent %q, want %q", f.sent, want)
	}
}

func TestLogNotify(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) }) // runs when the test ends

	if err := (Log{}).Notify(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "hello") {
		t.Errorf("log output %q does not contain the message", buf.String())
	}
}

func TestWebhookPostsJSON(t *testing.T) {
	var method, contentType string
	var got map[string]string // a map is like a Python dict
	var decodeErr error
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, contentType = r.Method, r.Header.Get("Content-Type")
		decodeErr = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(http.StatusNoContent) // 204: a 2xx other than 200
	}))
	defer srv.Close()

	hook := Webhook{URL: srv.URL, Client: srv.Client()}
	if err := hook.Notify(context.Background(), `a "quoted" message`); err != nil {
		t.Fatal(err)
	}
	if decodeErr != nil {
		t.Fatal(decodeErr)
	}
	if method != http.MethodPost || contentType != "application/json" {
		t.Errorf("method %q, content type %q", method, contentType)
	}
	if len(got) != 1 || got["text"] != `a "quoted" message` {
		t.Errorf("body %v", got)
	}
}

func TestWebhookRejectsNon2xx(t *testing.T) {
	for _, code := range []int{302, 400, 404, 500} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/elsewhere" {
				return // answers 200, so following the redirect would hide the 302
			}
			w.Header().Set("Location", "/elsewhere")
			w.WriteHeader(code)
		}))
		// A nil Client must work too.
		err := Webhook{URL: srv.URL}.Notify(context.Background(), "x")
		if err == nil {
			t.Errorf("status %d: got no error", code)
		}
		srv.Close()
	}
}

func TestWebhookErrorHidesURL(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close() // nothing listens there now, so the POST fails

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // already cancelled

	for _, u := range []string{srv.URL + "/SECRET", "http://bad host/SECRET"} {
		err := Webhook{URL: u}.Notify(context.Background(), "x")
		if err == nil || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("URL %q: got error %v", u, err)
		}
	}

	err := Webhook{URL: srv.URL}.Notify(ctx, "x")
	if !errors.Is(err, context.Canceled) {
		t.Errorf("got %v, want context.Canceled", err)
	}
}
