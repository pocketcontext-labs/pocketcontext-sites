//go:build linux && sites_drop

package dropsupervisor

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func TestProxyMutationsSkipPerRequestSyncfsBarrier(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Set-Cookie", "session=fixture")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, "committed")
	}))
	defer backend.Close()
	u, _ := url.Parse(backend.URL)
	t.Setenv("CREW_DROP_BACKEND_ADDR", u.Host)
	s := testService(t)
	s.data("ready", nil)

	var flushes atomic.Int32
	s.disk = &volumeBarrier{flush: func() error {
		flushes.Add(1)
		return errors.New("per-request syncfs must not run")
	}}

	guest := httptest.NewServer(http.HandlerFunc(s.public))
	defer guest.Close()

	resp, err := http.Post(guest.URL+"/api/sites/write", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusCreated || string(body) != "committed" || resp.Header.Get("Set-Cookie") == "" {
		t.Fatalf("unexpected proxy reply: status=%d cookie=%q body=%q", resp.StatusCode, resp.Header.Get("Set-Cookie"), string(body))
	}
	if flushes.Load() != 0 {
		t.Fatalf("expected 0 per-request syncfs flushes, got %d", flushes.Load())
	}
}

func TestProxyErrorSetsNoStoreCacheControl(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "http://sites.example/api/sites/read", nil)
	rec := httptest.NewRecorder()
	proxyError(rec, req, errors.New("connection refused"))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 Bad Gateway, got %d", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("expected Cache-Control=no-store on 502, got %q", got)
	}
}

func TestPublicBlockedControlAndHookPathsSetNoStore(t *testing.T) {
	s := testService(t)
	s.data("ready", nil)
	for _, path := range []string{"/control/sync", "/hooks/suspend"} {
		req := httptest.NewRequest(http.MethodPost, "http://sites.example"+path, nil)
		rec := httptest.NewRecorder()
		s.public(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s: expected 404, got %d", path, rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("%s: expected Cache-Control=no-store, got %q", path, got)
		}
	}
}

func TestCanceledDiskWaitNeverCompletesAsSuccess(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	gate := make(chan struct{})
	start := make(chan struct{})
	b := &volumeBarrier{flush: func() error { close(start); <-gate; return nil }}
	result := make(chan error, 1)
	go func() { result <- b.wait(ctx) }()
	<-start
	cancel()
	if err := <-result; err != context.Canceled {
		t.Fatal(err)
	}
	close(gate)
}
