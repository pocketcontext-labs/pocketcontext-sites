package client

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParsePreviewConfigValidation(t *testing.T) {
	a, err := parseArgs([]string{"--preview-host", "demo.trycloudflare.com"}, []string{"preview-host", "preview-addr", "domain"}, []string{"hosted"})
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	cfg, err := parsePreviewConfig(a, 8109)
	if err != nil {
		t.Fatalf("parsePreviewConfig: %v", err)
	}
	if cfg == nil || cfg.Host != "demo.trycloudflare.com" || cfg.Addr != defaultPreviewAddr {
		t.Fatalf("unexpected cfg: %+v", cfg)
	}

	// Same port as project must fail.
	aSame, _ := parseArgs([]string{"--preview-host", "demo.trycloudflare.com", "--preview-addr", "127.0.0.1:8109"}, []string{"preview-host", "preview-addr"}, nil)
	if _, err := parsePreviewConfig(aSame, 8109); err == nil {
		t.Fatal("expected error when preview-addr port equals project port")
	}

	// Combining with --hosted must fail.
	aHosted, _ := parseArgs([]string{"--preview-host", "demo.trycloudflare.com", "--hosted"}, []string{"preview-host"}, []string{"hosted"})
	if _, err := parsePreviewConfig(aHosted, 8109); err == nil {
		t.Fatal("expected error when combining --preview-host with --hosted")
	}
}

func TestSingleOriginPreviewHandlerSecurityAndRouting(t *testing.T) {
	h, err := newSingleOriginPreviewHandler(&previewConfig{
		Host: "demo.trycloudflare.com",
		Addr: "127.0.0.1:18108",
	}, 18109)
	if err != nil {
		t.Fatalf("newSingleOriginPreviewHandler: %v", err)
	}

	// Wrong Host -> 403
	req := httptest.NewRequest(http.MethodGet, "http://evil.example/", nil)
	req.Host = "evil.example"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("wrong host: got %d want 403", rec.Code)
	}

	// Wrong Origin -> 403
	req = httptest.NewRequest(http.MethodPost, "http://demo.trycloudflare.com/_s/forms/contact", nil)
	req.Host = "demo.trycloudflare.com"
	req.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("wrong origin: got %d want 403", rec.Code)
	}

	// /_ redirects to /_/
	req = httptest.NewRequest(http.MethodGet, "http://demo.trycloudflare.com/_", nil)
	req.Host = "demo.trycloudflare.com"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/_/" {
		t.Fatalf("/_ redirect: got %d loc=%q", rec.Code, rec.Header().Get("Location"))
	}

	// /_/ serves embedded admin HTML with rewritten /_/assets/ paths
	req = httptest.NewRequest(http.MethodGet, "http://demo.trycloudflare.com/_/", nil)
	req.Host = "demo.trycloudflare.com"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/_/ status: got %d want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"/_/assets/`) {
		t.Fatalf("/_/ expected rewritten /_/assets/ references in HTML: %s", rec.Body.String())
	}

	// /_/login.js redirects to /_/ after redeem
	req = httptest.NewRequest(http.MethodGet, "http://demo.trycloudflare.com/_/login.js", nil)
	req.Host = "demo.trycloudflare.com"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `location.replace("/_/")`) {
		t.Fatalf("/_/login.js unexpected response: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// Local-only management APIs and /mcp must return 404 on preview origin
	for _, blocked := range []string{
		"/api/bundle/token",
		"/api/bundle/stop",
		"/api/bundle/flush",
		"/api/bundle/login-code",
		"/api/bundle/enable-tcp",
		"/mcp",
		"/bundle/login",
		"/internal/sites/flush-analytics",
	} {
		req = httptest.NewRequest(http.MethodPost, "http://demo.trycloudflare.com"+blocked, nil)
		req.Host = "demo.trycloudflare.com"
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("blocked path %s: got %d want 404", blocked, rec.Code)
		}
	}
}
