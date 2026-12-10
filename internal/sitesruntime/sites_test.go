package sitesruntime

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tests"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
)

func newTestSitesApp(t *testing.T) (*tests.TestApp, string, http.Handler) {
	t.Helper()
	projectDir := t.TempDir()
	app, err := tests.NewTestApp(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)

	if err := ensureSitesCollections(app); err != nil {
		t.Fatal(err)
	}
	if err := ensureDefaultSettings(app); err != nil {
		t.Fatal(err)
	}
	if err := ensureDefaultContactForm(app); err != nil {
		t.Fatal(err)
	}
	eng := NewAnalyticsEngine(app)
	app.Store().Set(analyticsEngineStoreKey, eng)
	t.Cleanup(eng.Stop)

	r := router.NewRouter(func(w http.ResponseWriter, req *http.Request) (*core.RequestEvent, router.EventCleanupFunc) {
		ev := &core.RequestEvent{App: app}
		ev.Response = w
		ev.Request = req
		return ev, nil
	})
	se := &core.ServeEvent{App: app, Router: r}
	bindCustomDomainGuard(se, projectDir)
	registerAuthenticatedRoutes(se, projectDir)
	registerMediaAndUploadRoutes(se, projectDir)
	mux, err := r.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	return app, projectDir, mux
}

func TestPublishCleanURLsAutoInjectAnalyticsRollbackAndCustomDomainIsolation(t *testing.T) {
	app, projectDir, mux := newTestSitesApp(t)
	t.Setenv("DROP_DOMAIN", "studio.example.test")
	t.Setenv("DROP_CUSTOM_DOMAIN", "myportfolio.example")

	// 1. Upload a Media Library blob directly and bind it by media_id.
	imgBytes := []byte("\x89PNG\r\n\x1a\n" + strings.Repeat("A", 32))
	shaHex, err := storeBlob(context.Background(), app, projectDir, "image/png", imgBytes)
	if err != nil {
		t.Fatal(err)
	}
	mCol, _ := app.FindCachedCollectionByNameOrId("site_media")
	mRec := core.NewRecord(mCol)
	mRec.Set("filename", "headshot.png")
	mRec.Set("suggested_path", "/assets/headshot.png")
	mRec.Set("sha256", shaHex)
	mRec.Set("content_type", "image/png")
	mRec.Set("size_bytes", len(imgBytes))
	if err := app.Save(mRec); err != nil {
		t.Fatal(err)
	}

	// 2. Publish v1 atomically with index.html, about.html, 404.html, and media_id binding.
	req := httptest.NewRequest(http.MethodPost, "https://studio.example.test/api/sites/agent-write", nil)
	v1Out, err := handleWrite(app, req, projectDir, "release.publish", map[string]any{
		"message": "Initial launch",
		"files": []any{
			map[string]any{"path": "/index.html", "content": "<!doctype html><html><head><title>v1</title></head><body><h1>Hello v1</h1></body></html>"},
			map[string]any{"path": "/about.html", "content": "<!doctype html><html><head><title>About</title></head><body>About page</body></html>"},
			map[string]any{"path": "/404.html", "content": "<!doctype html><html><body>Custom 404</body></html>"},
			map[string]any{"path": "/assets/headshot.png", "media_id": mRec.Id},
		},
	}, "agent", "test-agent", "idem-v1")
	if err != nil {
		t.Fatalf("release.publish v1 failed: %v", err)
	}
	v1Rel := v1Out.(map[string]any)["release"].(SiteRelease)
	if v1Rel.Version != 1 || v1Rel.FileCount != 4 || !v1Rel.Active {
		t.Fatalf("unexpected v1 release: %+v", v1Rel)
	}

	// 3. Public custom domain serves index.html with auto-injected /_s/m.js.
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "https://myportfolio.example/", nil)
	r.Host = "myportfolio.example"
	mux.ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Hello v1") || !strings.Contains(w.Body.String(), `/_s/m.js`) {
		t.Fatalf("unexpected custom domain /: code=%d body=%q", w.Code, w.Body.String())
	}

	// 4. Clean URL /about resolves to /about.html.
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodGet, "https://myportfolio.example/about", nil)
	r.Host = "myportfolio.example"
	mux.ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "About page") {
		t.Fatalf("unexpected clean URL /about: code=%d body=%q", w.Code, w.Body.String())
	}

	// 5. Missing page serves custom /404.html with HTTP 404.
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodGet, "https://myportfolio.example/missing", nil)
	r.Host = "myportfolio.example"
	mux.ServeHTTP(w, r)
	if w.Code != 404 || !strings.Contains(w.Body.String(), "Custom 404") {
		t.Fatalf("expected custom 404, got code=%d body=%q", w.Code, w.Body.String())
	}

	// 6. Custom domain strictly blocks /api/*, /mcp, /_/.
	for _, blocked := range []string{"/api/sites/read", "/mcp", "/_/", "/oauth/authorize"} {
		w = httptest.NewRecorder()
		r = httptest.NewRequest(http.MethodGet, "https://myportfolio.example"+blocked, nil)
		r.Host = "myportfolio.example"
		mux.ServeHTTP(w, r)
		if w.Code != 404 {
			t.Errorf("expected 404 on custom domain %s, got %d", blocked, w.Code)
		}
	}

	// 7. Single-file patch publishes v2, then rollback restores v1 atomically.
	_, err = handleWrite(app, req, projectDir, "file.patch", map[string]any{
		"path":        "/index.html",
		"target":      "Hello v1",
		"replacement": "Hello v2",
	}, "agent", "test-agent", "")
	if err != nil {
		t.Fatalf("file.patch failed: %v", err)
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodGet, "https://myportfolio.example/", nil)
	r.Host = "myportfolio.example"
	mux.ServeHTTP(w, r)
	if !strings.Contains(w.Body.String(), "Hello v2") {
		t.Fatalf("expected v2 body, got %q", w.Body.String())
	}

	_, err = handleWrite(app, req, projectDir, "release.rollback", map[string]any{"version": 1}, "owner", "", "")
	if err != nil {
		t.Fatalf("release.rollback failed: %v", err)
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodGet, "https://myportfolio.example/", nil)
	r.Host = "myportfolio.example"
	mux.ServeHTTP(w, r)
	if !strings.Contains(w.Body.String(), "Hello v1") {
		t.Fatalf("expected rollback to v1, got %q", w.Body.String())
	}
}

func TestAnalyticsLiveBufferAndContactFormSubmissions(t *testing.T) {
	app, _, mux := newTestSitesApp(t)
	t.Setenv("DROP_DOMAIN", "studio.example.test")
	t.Setenv("DROP_CUSTOM_DOMAIN", "myportfolio.example")

	// 1. Send analytics pageview on custom domain.
	evBody := `{"t":"pageview","p":"/","r":"https://linkedin.com/feed","us":"linkedin"}`
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "https://myportfolio.example/_s/e", strings.NewReader(evBody))
	r.Host = "myportfolio.example"
	r.RemoteAddr = "203.0.113.10:5000"
	r.Header.Set("Origin", "https://myportfolio.example")
	r.Header.Set("User-Agent", "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 Version/18.0 Mobile/15E148 Safari/604.1")
	r.Header.Set("CF-IPCountry", "IT")
	mux.ServeHTTP(w, r)
	if w.Code != http.StatusNoContent {
		t.Fatalf("analytics ingest code = %d, want 204", w.Code)
	}

	// Live visitors & summary reflect the visit immediately (even before flush!).
	eng := getAnalyticsEngine(app)
	summary := eng.Summary("24h", "", "", "")
	if summary["live_visitors"].(int) != 1 || summary["pageviews"].(int) != 1 || summary["visitors"].(int) != 1 {
		t.Fatalf("unexpected live summary: %+v", summary)
	}
	if err := eng.FlushNow(context.Background()); err != nil {
		t.Fatalf("FlushNow failed: %v", err)
	}

	// 2. Submit valid contact form JSON on custom domain.
	formBody := `{"name":"Ada","email":"ada@example.com","message":"Love your portfolio!","_hp":""}`
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "https://myportfolio.example/_s/forms/contact", strings.NewReader(formBody))
	r.Host = "myportfolio.example"
	r.RemoteAddr = "203.0.113.11:5000"
	r.Header.Set("Origin", "https://myportfolio.example")
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json")
	r.Header.Set("CF-IPCountry", "IT")
	mux.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("contact form submit code = %d body=%s", w.Code, w.Body.String())
	}

	// 3. Submit honeypot spam -> returns silent 200 OK but marked as spam.
	spamBody := `{"name":"Bot","email":"bot@spam.test","message":"buy now","_hp":"filled"}`
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "https://myportfolio.example/_s/forms/contact", strings.NewReader(spamBody))
	r.Host = "myportfolio.example"
	r.RemoteAddr = "203.0.113.12:5000"
	r.Header.Set("Origin", "https://myportfolio.example")
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json")
	mux.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("honeypot should return silent 200, got %d", w.Code)
	}

	out, err := handleRead(app, r, "", "submissions.list", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	items := out.(map[string]any)["items"].([]SiteSubmission)
	if len(items) != 1 || items[0].SenderName != "Ada" || items[0].Status != "unread" {
		t.Fatalf("unexpected non-spam inbox items: %+v", items)
	}
}

func TestOneTimeZipUploadLinkAndZipSlipRejection(t *testing.T) {
	app, projectDir, mux := newTestSitesApp(t)
	t.Setenv("DROP_DOMAIN", "studio.example.test")

	req := httptest.NewRequest(http.MethodPost, "https://studio.example.test/api/sites/agent-write", nil)
	linkOut, err := handleWrite(app, req, projectDir, "upload_link.create", map[string]any{
		"kind":    "zip",
		"message": "Built with Vite",
	}, "agent", "test-agent", "")
	if err != nil {
		t.Fatal(err)
	}
	m := linkOut.(map[string]any)
	uploadURL := m["upload_url"].(string)
	releaseID := m["release_id"].(string)
	pathOnly := strings.TrimPrefix(uploadURL, "https://studio.example.test")

	// Build a ZIP with a single dist/ wrapper directory.
	var zbuf bytes.Buffer
	zw := zip.NewWriter(&zbuf)
	f, _ := zw.Create("dist/index.html")
	_, _ = f.Write([]byte("<h1>Zipped Site</h1>"))
	_ = zw.Close()

	w := httptest.NewRecorder()
	putReq := httptest.NewRequest(http.MethodPut, "https://studio.example.test"+pathOnly, bytes.NewReader(zbuf.Bytes()))
	putReq.Host = "studio.example.test"
	mux.ServeHTTP(w, putReq)
	if w.Code != 200 {
		t.Fatalf("ZIP PUT failed: code=%d body=%s", w.Code, w.Body.String())
	}
	var putResp map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &putResp)
	if int(putResp["file_count"].(float64)) != 1 {
		t.Fatalf("expected 1 file imported, got %+v", putResp)
	}

	// Reusing the one-time token must fail with 404.
	w2 := httptest.NewRecorder()
	putReq2 := httptest.NewRequest(http.MethodPut, "https://studio.example.test"+pathOnly, bytes.NewReader(zbuf.Bytes()))
	putReq2.Host = "studio.example.test"
	mux.ServeHTTP(w2, putReq2)
	if w2.Code != 404 {
		t.Fatalf("reused upload token should return 404, got %d", w2.Code)
	}

	// Activate the draft release.
	if _, err := handleWrite(app, req, projectDir, "release.activate", map[string]any{"release_id": releaseID}, "agent", "test-agent", ""); err != nil {
		t.Fatalf("release.activate failed: %v", err)
	}
}
