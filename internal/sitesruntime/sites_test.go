package sitesruntime

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tests"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/pocketcontext-labs/pocketcontext-core/wakewebhook"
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

	wakeHook := wakewebhook.New(wakewebhook.Config{
		StorePath: filepath.Join(t.TempDir(), "sites-wake-webhook.json"),
		AppName:   "sites",
	})
	wakeHook.Attach(app)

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
	actOut, err := handleWrite(app, req, projectDir, "release.activate", map[string]any{"release_id": releaseID}, "agent", "test-agent", "")
	if err != nil {
		t.Fatalf("release.activate failed: %v", err)
	}
	actMap := actOut.(map[string]any)
	if actMap["public_status"] != "awaiting_custom_domain" {
		t.Fatalf("expected public_status=awaiting_custom_domain without custom domain, got %+v", actMap)
	}
	if _, hasLive := actMap["live_url"]; hasLive {
		t.Fatalf("did not expect live_url without custom domain, got %+v", actMap)
	}
	if warn, _ := actMap["warning"].(string); !strings.Contains(warn, "NOT publicly reachable yet") {
		t.Fatalf("expected explicit warning without custom domain, got %q", warn)
	}
}

func TestWorkspaceInfoAndPublishDeliveryNoticesWithoutAndWithCustomDomain(t *testing.T) {
	const canonicalID = "1234567890abcde"
	const manageURL = "https://drop.example.test/#/apps/1234567890abcde?section=custom-domain"

	for _, rawEnvID := range []string{"d-" + canonicalID, canonicalID} {
		t.Run("DROP_APP_ID="+rawEnvID, func(t *testing.T) {
			app, projectDir, _ := newTestSitesApp(t)
			t.Setenv("DROP_APP_ID", rawEnvID)
			t.Setenv("DROP_DOMAIN", "studio.example.test")
			t.Setenv("DROP_APP_MANAGE_URL", manageURL)
			t.Setenv("DROP_CUSTOM_DOMAIN", "")

			req := httptest.NewRequest(http.MethodPost, "https://studio.example.test/api/sites/read", nil)

			// Before any release and without custom domain.
			rawInfo, err := handleRead(app, req, projectDir, "workspace.info", map[string]any{})
			if err != nil {
				t.Fatalf("workspace.info failed: %v", err)
			}
			info := rawInfo.(WorkspaceInfo)
			if info.DropAppID != canonicalID || info.PublicStatus != "awaiting_release_and_domain" || info.ManageURL != manageURL {
				t.Fatalf("unexpected workspace.info before publish: %+v", info)
			}
			if !strings.Contains(info.PublicServingNotice, "studio.example.test") ||
				!strings.Contains(info.PublicServingNotice, "custom_domain.set") ||
				!strings.Contains(info.PublicServingNotice, canonicalID) ||
				strings.Contains(info.PublicServingNotice, "d-"+canonicalID) {
				t.Fatalf("expected canonical drop_app_id without d- in PublicServingNotice, got %q", info.PublicServingNotice)
			}

			// Publish v1 without custom domain -> staged/awaiting_custom_domain with canonical drop_app_id & warning.
			pubOut, err := handleWrite(app, req, projectDir, "release.publish", map[string]any{
				"message": "First build",
				"files":   []any{map[string]any{"path": "/index.html", "content": "<h1>Hello</h1>"}},
			}, "agent", "test-agent", "")
			if err != nil {
				t.Fatalf("release.publish failed: %v", err)
			}
			pubMap := pubOut.(map[string]any)
			if pubMap["public_status"] != "awaiting_custom_domain" || pubMap["drop_app_id"] != canonicalID || pubMap["manage_url"] != manageURL {
				t.Fatalf("unexpected publish output without custom domain: %+v", pubMap)
			}
			if _, hasLive := pubMap["live_url"]; hasLive {
				t.Fatalf("did not expect live_url without custom domain: %+v", pubMap)
			}
			if warn, _ := pubMap["warning"].(string); !strings.Contains(warn, "custom_domain.set") ||
				!strings.Contains(warn, canonicalID) ||
				strings.Contains(warn, "d-"+canonicalID) {
				t.Fatalf("expected canonical drop_app_id without d- in warning, got %q", warn)
			}

			// workspace.info after publish still without custom domain.
			rawInfo, err = handleRead(app, req, projectDir, "workspace.info", map[string]any{})
			if err != nil {
				t.Fatalf("workspace.info after publish failed: %v", err)
			}
			info = rawInfo.(WorkspaceInfo)
			if info.PublicStatus != "awaiting_custom_domain" || info.DropAppID != canonicalID {
				t.Fatalf("expected awaiting_custom_domain + canonical drop_app_id, got %+v", info)
			}

			// Once DROP_CUSTOM_DOMAIN is attached, workspace.info and rollback report live_url cleanly.
			t.Setenv("DROP_CUSTOM_DOMAIN", "mysite.example")
			rawInfo, err = handleRead(app, req, projectDir, "workspace.info", map[string]any{})
			if err != nil {
				t.Fatalf("workspace.info with custom domain failed: %v", err)
			}
			info = rawInfo.(WorkspaceInfo)
			if info.PublicStatus != "live" || info.PublicServingNotice != "" || info.SiteURL != "https://mysite.example" {
				t.Fatalf("expected live workspace.info with custom domain, got %+v", info)
			}
			rbOut, err := handleWrite(app, req, projectDir, "release.rollback", map[string]any{"version": 1}, "agent", "test-agent", "")
			if err != nil {
				t.Fatalf("release.rollback failed: %v", err)
			}
			rbMap := rbOut.(map[string]any)
			if rbMap["public_status"] != "live" || rbMap["live_url"] != "https://mysite.example" {
				t.Fatalf("expected live_url on rollback with custom domain, got %+v", rbMap)
			}
			if _, hasWarn := rbMap["warning"]; hasWarn {
				t.Fatalf("did not expect warning when custom domain is live: %+v", rbMap)
			}
		})
	}
}

func TestResendFormAlertsAndWakeWebhookAgentMCPParity(t *testing.T) {
	app, projectDir, _ := newTestSitesApp(t)
	req := httptest.NewRequest(http.MethodPost, "https://studio.example.test/api/sites/agent-write", nil)

	// 1. Agent/MCP can configure Resend settings, and API key remains write-only.
	setOut, err := handleWrite(app, req, projectDir, "settings.update", map[string]any{
		"resend_api_key":    "re_test_secret_12345",
		"resend_from_email": "alerts@portochiaro.example",
	}, "agent", "test-agent", "")
	if err != nil {
		t.Fatalf("agent settings.update Resend failed: %v", err)
	}
	settings := setOut.(SiteSettings)
	if !settings.ResendConfigured || settings.ResendFromEmail != "alerts@portochiaro.example" {
		t.Fatalf("unexpected Resend settings: %+v", settings)
	}
	rawJSON, _ := json.Marshal(settings)
	if strings.Contains(string(rawJSON), "re_test_secret_12345") {
		t.Fatalf("Resend API key leaked in JSON response: %s", rawJSON)
	}

	// 2. Agent/MCP can configure form webhook & email alerts, still enforcing SSRF protection.
	if _, err := handleWrite(app, req, projectDir, "form.update", map[string]any{
		"slug":               "contact",
		"notify_webhook_url": "http://127.0.0.1:9999/hook",
	}, "agent", "test-agent", ""); err == nil {
		t.Fatalf("expected SSRF rejection for loopback webhook URL")
	}

	formOut, err := handleWrite(app, req, projectDir, "form.update", map[string]any{
		"slug":                  "contact",
		"notify_webhook_url":    "https://hooks.slack.com/services/T000/B000/secret",
		"notify_webhook_format": "slack",
		"notify_email_to":       "owner@portochiaro.example",
	}, "agent", "test-agent", "")
	if err != nil {
		t.Fatalf("agent form.update alerts failed: %v", err)
	}
	form := formOut.(SiteForm)
	if !form.WebhookConfigured || form.NotifyWebhookFormat != "slack" || form.NotifyEmailTo != "owner@portochiaro.example" {
		t.Fatalf("unexpected updated form: %+v", form)
	}
	formJSON, _ := json.Marshal(form)
	if strings.Contains(string(formJSON), "hooks.slack.com") {
		t.Fatalf("notify_webhook_url leaked in form response: %s", formJSON)
	}

	// 3. Clearing form webhook & email + Resend key via agent works, and form.test_alert is allowed (returns 400 unconfigured, NOT 403).
	if _, err := handleWrite(app, req, projectDir, "form.update", map[string]any{
		"slug":               "contact",
		"notify_webhook_url": "",
		"notify_email_to":    "",
	}, "agent", "test-agent", ""); err != nil {
		t.Fatalf("agent clearing form alerts failed: %v", err)
	}
	if _, err := handleWrite(app, req, projectDir, "form.test_alert", map[string]any{
		"slug": "contact",
	}, "agent", "test-agent", ""); err == nil || !strings.Contains(err.Error(), "No webhook URL or email recipient") {
		t.Fatalf("expected 400 unconfigured from agent form.test_alert (not 403), got: %v", err)
	}

	// 4. Wake webhook parity: wake_webhook.get, wake_webhook.update, wake_webhook.test via agent/MCP.
	statusOut, err := handleRead(app, req, projectDir, "wake_webhook.get", map[string]any{})
	if err != nil {
		t.Fatalf("wake_webhook.get failed: %v", err)
	}
	st := statusOut.(wakewebhook.Status)
	if st.Enabled || st.URLConfigured {
		t.Fatalf("expected unconfigured initial wake webhook, got %+v", st)
	}

	if _, err := handleWrite(app, req, projectDir, "wake_webhook.update", map[string]any{
		"enabled": true,
		"url":     "http://127.0.0.1:8080/wake",
	}, "agent", "test-agent", ""); err == nil {
		t.Fatalf("expected SSRF/HTTPS rejection for loopback wake webhook URL")
	}

	updOut, err := handleWrite(app, req, projectDir, "wake_webhook.update", map[string]any{
		"enabled": true,
		"url":     "https://hooks.example.com/wake/secret-path",
		"secret":  "whsec_super_secret_token",
		"topics":  []any{"contact"},
	}, "agent", "test-agent", "")
	if err != nil {
		t.Fatalf("agent wake_webhook.update failed: %v", err)
	}
	st = updOut.(wakewebhook.Status)
	if !st.Enabled || !st.URLConfigured || !st.SecretConfigured || st.ReceiverHost != "hooks.example.com" || len(st.Topics) != 1 || st.Topics[0] != "contact" {
		t.Fatalf("unexpected wake webhook status: %+v", st)
	}
	stJSON, _ := json.Marshal(st)
	if strings.Contains(string(stJSON), "secret-path") || strings.Contains(string(stJSON), "whsec_super_secret_token") {
		t.Fatalf("wake webhook credentials leaked in status JSON: %s", stJSON)
	}

	// Clear wake webhook cleanly and verify wake_webhook.test returns validation error (not 403).
	clearOut, err := handleWrite(app, req, projectDir, "wake_webhook.update", map[string]any{
		"clear": true,
	}, "agent", "test-agent", "")
	if err != nil {
		t.Fatalf("agent wake_webhook.update clear failed: %v", err)
	}
	if clearOut.(wakewebhook.Status).URLConfigured {
		t.Fatalf("expected cleared wake webhook, got %+v", clearOut)
	}
	if _, err := handleWrite(app, req, projectDir, "wake_webhook.test", map[string]any{}, "agent", "test-agent", ""); err == nil {
		t.Fatalf("expected error testing unconfigured wake webhook")
	}
}

func TestFormAntiSpamChallengeHeuristicsBlocklistAndRepeatSpammer(t *testing.T) {
	app, projectDir, mux := newTestSitesApp(t)
	t.Setenv("DROP_DOMAIN", "studio.example.test")
	t.Setenv("DROP_CUSTOM_DOMAIN", "myportfolio.example")

	adminReq := httptest.NewRequest(http.MethodPost, "https://studio.example.test/api/sites/agent-write", nil)
	createdRaw, err := handleWrite(app, adminReq, projectDir, "form.create", map[string]any{
		"slug":           "say-hello",
		"name":           "Say Hello",
		"honeypot_field": "company_website",
		"min_submit_ms":  0,
	}, "agent", "test-agent", "")
	if err != nil {
		t.Fatalf("form.create failed: %v", err)
	}
	created := createdRaw.(SiteForm)
	if !created.RequireChallenge || created.ChallengePath != "/_s/forms/say-hello/challenge" {
		t.Fatalf("expected require_challenge=true by default on new form, got %+v", created)
	}

	ipCounter := 1
	nextIP := func() string {
		ipCounter++
		return "203.0.113." + string(rune('0'+ipCounter%9)) + "1:5000"
	}
	submitJSON := func(body map[string]any, extraHeaders map[string]string) SiteSubmission {
		t.Helper()
		b, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "https://myportfolio.example/_s/forms/say-hello", bytes.NewReader(b))
		r.Host = "myportfolio.example"
		r.RemoteAddr = nextIP()
		r.Header.Set("Origin", "https://myportfolio.example")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json")
		for k, v := range extraHeaders {
			r.Header.Set(k, v)
		}
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("form submit code = %d body=%s", w.Code, w.Body.String())
		}
		var resp map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode submit resp: %v", err)
		}
		id, _ := resp["id"].(string)
		rec, err := app.FindRecordById("site_submissions", id)
		if err != nil {
			t.Fatalf("find submission %s: %v", id, err)
		}
		return recordToSiteSubmission(rec)
	}
	fetchSolvedChallenge := func() (string, string) {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "https://myportfolio.example/_s/forms/say-hello/challenge", nil)
		r.Host = "myportfolio.example"
		r.RemoteAddr = nextIP()
		r.Header.Set("Origin", "https://myportfolio.example")
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("challenge GET code = %d body=%s", w.Code, w.Body.String())
		}
		var ch map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &ch); err != nil {
			t.Fatalf("decode challenge: %v", err)
		}
		token := ch["token"].(string)
		salt := ch["salt"].(string)
		diff := int(ch["difficulty"].(float64))
		sol, err := solveChallenge(salt, diff)
		if err != nil {
			t.Fatalf("solveChallenge: %v", err)
		}
		return token, sol
	}

	// 1. Missing challenge on protected form -> challenge_missing.
	sub := submitJSON(map[string]any{"name": "Bot", "email": "bot@example.com", "message": "No challenge"}, nil)
	if sub.Status != "spam" || sub.SpamReason != "challenge_missing" {
		t.Fatalf("expected challenge_missing, got status=%s reason=%s", sub.Status, sub.SpamReason)
	}

	// 2. Tampered signature -> challenge_invalid.
	sub = submitJSON(map[string]any{"name": "Bot", "email": "bot2@example.com", "message": "Fake", "_challenge": "abc.def", "_solution": "1"}, nil)
	if sub.Status != "spam" || sub.SpamReason != "challenge_invalid" {
		t.Fatalf("expected challenge_invalid, got status=%s reason=%s", sub.Status, sub.SpamReason)
	}

	// 3. Valid token with wrong PoW solution -> challenge_pow.
	tokBadPow, _ := fetchSolvedChallenge()
	sub = submitJSON(map[string]any{"name": "Bot", "email": "bot3@example.com", "message": "Wrong pow", "_challenge": tokBadPow, "_solution": "not-a-valid-solution-zzzz"}, nil)
	if sub.Status != "spam" || sub.SpamReason != "challenge_pow" {
		t.Fatalf("expected challenge_pow, got status=%s reason=%s", sub.Status, sub.SpamReason)
	}

	// 4. Valid challenge + PoW passes cleanly and strips internal fields.
	tokOK, solOK := fetchSolvedChallenge()
	sub = submitJSON(map[string]any{
		"name":       "Grace Hopper",
		"email":      "grace@example.com",
		"message":    "Would love to try Drop!",
		"_challenge": tokOK,
		"_solution":  solOK,
	}, map[string]string{"Sec-Fetch-Site": "same-origin"})
	if sub.Status != "unread" || sub.SpamReason != "" {
		t.Fatalf("expected clean unread submission, got status=%s reason=%s", sub.Status, sub.SpamReason)
	}
	if _, leaked := sub.Payload["_challenge"]; leaked {
		t.Fatalf("expected _challenge stripped from stored payload: %+v", sub.Payload)
	}

	// 5. Replaying the same solved challenge -> challenge_replayed.
	sub = submitJSON(map[string]any{
		"name":       "Grace Hopper",
		"email":      "grace@example.com",
		"message":    "Replay attempt",
		"_challenge": tokOK,
		"_solution":  solOK,
	}, nil)
	if sub.Status != "spam" || sub.SpamReason != "challenge_replayed" {
		t.Fatalf("expected challenge_replayed, got status=%s reason=%s", sub.Status, sub.SpamReason)
	}

	// 6. Server-enforced min_submit_ms catches fast submissions even with valid PoW.
	if _, err := handleWrite(app, adminReq, projectDir, "form.update", map[string]any{
		"slug":          "say-hello",
		"min_submit_ms": 5000,
	}, "agent", "test-agent", ""); err != nil {
		t.Fatalf("form.update min_submit_ms: %v", err)
	}
	tokFast, solFast := fetchSolvedChallenge()
	sub = submitJSON(map[string]any{
		"name":       "Speedy Bot",
		"email":      "fast@example.com",
		"message":    "Submitted instantly",
		"_challenge": tokFast,
		"_solution":  solFast,
	}, nil)
	if sub.Status != "spam" || sub.SpamReason != "too_fast" {
		t.Fatalf("expected too_fast, got status=%s reason=%s", sub.Status, sub.SpamReason)
	}

	// Reset min_submit_ms to 0 and configure blocked_domains for remaining heuristic tests.
	if _, err := handleWrite(app, adminReq, projectDir, "form.update", map[string]any{
		"slug":            "say-hello",
		"min_submit_ms":   0,
		"blocked_domains": []any{"firstleadgen.com", "boostleadgen.com"},
	}, "agent", "test-agent", ""); err != nil {
		t.Fatalf("form.update blocked_domains: %v", err)
	}

	// 7. Content & header heuristics (BBCode, empty message, duplicate name/message, >=3 links, cross-site).
	heuristicCases := []struct {
		name       string
		payload    map[string]any
		headers    map[string]string
		wantReason string
	}{
		{"bbcode", map[string]any{"name": "Henry", "email": "h1@example.com", "message": "Check [url=https://spam.test]this[/url]"}, nil, "bbcode"},
		{"empty_message", map[string]any{"name": "Dorman", "email": "h2@example.com", "message": "   "}, nil, "empty_message"},
		{"duplicate_name_message", map[string]any{"name": "TestUser", "email": "h3@example.com", "message": "testuser"}, nil, "duplicate_name_message"},
		{"too_many_links", map[string]any{"name": "Linker", "email": "h4@example.com", "message": "https://a.test https://b.test https://c.test"}, nil, "too_many_links"},
		{"cross_site", map[string]any{"name": "Cross", "email": "h5@example.com", "message": "Hello there"}, map[string]string{"Sec-Fetch-Site": "cross-site"}, "cross_site"},
		{"blocked_sender_domain", map[string]any{"name": "Kraig", "email": "hello@firstleadgen.com", "message": "Quick experiment"}, nil, "blocked_sender"},
		{"blocked_message_url", map[string]any{"name": "Cyrus", "email": "cyrus@other.example", "message": "Visit https://boostleadgen.com/demo"}, nil, "blocked_sender"},
	}
	for _, tc := range heuristicCases {
		tok, sol := fetchSolvedChallenge()
		tc.payload["_challenge"] = tok
		tc.payload["_solution"] = sol
		got := submitJSON(tc.payload, tc.headers)
		if got.Status != "spam" || got.SpamReason != tc.wantReason {
			t.Errorf("%s: got status=%s reason=%q, want spam/%q", tc.name, got.Status, got.SpamReason, tc.wantReason)
		}
	}

	// 8. Repeat-spammer auto-block: manually marking an email as spam blocks future submissions from that email.
	tok1, sol1 := fetchSolvedChallenge()
	first := submitJSON(map[string]any{
		"name":       "Cold Pitch",
		"email":      "pitch@outreach.example",
		"message":    "Can we improve your SEO?",
		"_challenge": tok1,
		"_solution":  sol1,
	}, nil)
	if first.Status != "unread" {
		t.Fatalf("expected initial submission unread, got %s", first.Status)
	}
	if _, err := handleWrite(app, adminReq, projectDir, "submission.update", map[string]any{
		"id":     first.ID,
		"status": "spam",
	}, "owner", "", ""); err != nil {
		t.Fatalf("submission.update spam: %v", err)
	}
	tok2, sol2 := fetchSolvedChallenge()
	second := submitJSON(map[string]any{
		"name":       "Different Name",
		"email":      "PITCH@outreach.example",
		"message":    "Following up again!",
		"_challenge": tok2,
		"_solution":  sol2,
	}, nil)
	if second.Status != "spam" || second.SpamReason != "repeat_spammer" {
		t.Fatalf("expected repeat_spammer auto-block, got status=%s reason=%q", second.Status, second.SpamReason)
	}
}

func TestFormWebhookSigningRetryAndTelemetry(t *testing.T) {
	app, projectDir, _ := newTestSitesApp(t)
	prevAllow := allowPrivateWebhookForTest
	prevDelay := webhookRetryBaseDelay
	allowPrivateWebhookForTest = true
	webhookRetryBaseDelay = 10 * time.Millisecond
	t.Cleanup(func() {
		allowPrivateWebhookForTest = prevAllow
		webhookRetryBaseDelay = prevDelay
	})

	const secret = "whsec_sites_flow_test_0123456789abcdef"
	var calls atomic.Int32
	var gotSig, gotEvent, gotDelivery string
	var gotBody []byte

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		body, _ := io.ReadAll(r.Body)
		gotSig = r.Header.Get(PocketContextSignatureHeader)
		gotEvent = r.Header.Get(PocketContextEventHeader)
		gotDelivery = r.Header.Get(PocketContextDeliveryHeader)
		gotBody = body
		if n == 2 {
			// Fail first retryable live attempt to verify backoff retry succeeds on attempt 2.
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(srv.Close)

	req := httptest.NewRequest(http.MethodPost, "https://studio.example.test/api/sites/agent-write", nil)
	out, err := handleWrite(app, req, projectDir, "form.update", map[string]any{
		"slug":                  "contact",
		"notify_webhook_url":    srv.URL + "/hooks/sites-lead",
		"notify_webhook_secret": secret,
		"notify_webhook_format": "generic",
	}, "agent", "test-agent", "")
	if err != nil {
		t.Fatalf("form.update failed: %v", err)
	}
	form := out.(SiteForm)
	if !form.WebhookConfigured || !form.WebhookSecretConfigured {
		t.Fatalf("expected webhook url & secret configured, got %+v", form)
	}
	rawJSON, _ := json.Marshal(form)
	if strings.Contains(string(rawJSON), secret) || strings.Contains(string(rawJSON), srv.URL) {
		t.Fatalf("credentials leaked in SiteForm JSON: %s", rawJSON)
	}

	// 1. Test alert delivers signed payload with non-empty Payload + test:true and updates telemetry.
	if _, err := handleWrite(app, req, projectDir, "form.test_alert", map[string]any{
		"slug": "contact",
	}, "agent", "test-agent", ""); err != nil {
		t.Fatalf("form.test_alert failed: %v", err)
	}
	wantSig := signWebhookPayload(secret, gotBody)
	if gotSig != wantSig {
		t.Fatalf("signature mismatch: got %q want %q", gotSig, wantSig)
	}
	if gotEvent != "form.submission" || gotDelivery != "test" {
		t.Fatalf("unexpected headers: event=%q delivery=%q", gotEvent, gotDelivery)
	}
	var env map[string]any
	if err := json.Unmarshal(gotBody, &env); err != nil {
		t.Fatalf("invalid json payload: %v", err)
	}
	if env["test"] != true {
		t.Fatalf("expected test=true in test alert payload, got %v", env["test"])
	}
	subMap, _ := env["submission"].(map[string]any)
	payloadMap, _ := subMap["payload"].(map[string]any)
	if len(payloadMap) == 0 {
		t.Fatalf("expected realistic non-empty submission.payload in test alert, got %s", gotBody)
	}

	// 2. Retry delivery succeeds after a transient 503 and records HTTP 202 telemetry.
	rec, err := app.FindFirstRecordByData("site_forms", "slug", "contact")
	if err != nil {
		t.Fatal(err)
	}
	deliverFormWebhookWithRetry(app, rec.Id, srv.URL+"/hooks/sites-lead", "generic", secret, "demo.example.test", SiteSubmission{
		ID:          "sub_live_1",
		FormID:      rec.Id,
		FormSlug:    "contact",
		Status:      "unread",
		SenderName:  "Elena Rossi",
		SenderEmail: "elena@northstar.io",
		Summary:     "Enterprise rollout",
		Payload:     map[string]any{"company": "Northstar Labs", "seat_count": 80},
		Created:     utcNowRFC3339(),
	})
	if calls.Load() != 3 {
		t.Fatalf("expected 1 test call + 2 retry calls = 3, got %d", calls.Load())
	}
	reloaded, err := app.FindRecordById("site_forms", rec.Id)
	if err != nil {
		t.Fatal(err)
	}
	sf := recordToSiteForm(reloaded)
	if sf.WebhookLastStatus != http.StatusAccepted || sf.WebhookLastError != "" || sf.WebhookLastDeliveryAt == "" {
		t.Fatalf("unexpected telemetry after retry: status=%d err=%q at=%q", sf.WebhookLastStatus, sf.WebhookLastError, sf.WebhookLastDeliveryAt)
	}
}

func TestAnalyticsRunMaintenanceSkipsUnchangedRollupsAndNoOpPrune(t *testing.T) {
	app, _, _ := newTestSitesApp(t)
	eng := getAnalyticsEngine(app)
	if eng == nil {
		t.Fatal("expected analytics engine")
	}

	evCol, err := app.FindCachedCollectionByNameOrId("analytics_events")
	if err != nil {
		t.Fatal(err)
	}
	yesterdayTS := time.Now().UTC().Truncate(24*time.Hour).Add(-2 * time.Hour).Unix()
	insertEvent := func(visitor, path, country string) {
		rec := core.NewRecord(evCol)
		rec.Set("ts", yesterdayTS)
		rec.Set("event_type", "pageview")
		rec.Set("path", path)
		rec.Set("visitor_hash", visitor)
		rec.Set("session_hash", visitor+"-s1")
		rec.Set("is_new_session", true)
		rec.Set("country", country)
		rec.Set("referrer_host", "direct")
		rec.Set("device_type", "desktop")
		rec.Set("os", "Linux")
		rec.Set("browser", "Chrome")
		if err := app.Save(rec); err != nil {
			t.Fatal(err)
		}
	}
	insertEvent("v1", "/", "IT")

	// First RunMaintenance rolls up yesterday's event into daily pages and dims.
	eng.RunMaintenance()

	pages1, err := app.FindAllRecords("analytics_daily_pages")
	if err != nil || len(pages1) != 1 {
		t.Fatalf("expected 1 daily page row, got %d (err=%v)", len(pages1), err)
	}
	dims1, err := app.FindAllRecords("analytics_daily_dims")
	if err != nil || len(dims1) == 0 {
		t.Fatalf("expected daily dim rows, got %d (err=%v)", len(dims1), err)
	}
	pageUpdatedBefore := pages1[0].GetString("updated")
	dimUpdatedBefore := dims1[0].GetString("updated")

	var changeCounterBefore int64
	if err := app.DB().NewQuery("PRAGMA total_changes").Row(&changeCounterBefore); err != nil {
		// Fallback check via record updated timestamps and SQLite data_version below.
		changeCounterBefore = -1
	}

	// Wait briefly so any Save() would advance millisecond updated timestamps.
	time.Sleep(15 * time.Millisecond)

	// Second RunMaintenance with no new historical events must not rewrite unchanged rows.
	eng.RunMaintenance()

	pages2, err := app.FindAllRecords("analytics_daily_pages")
	if err != nil || len(pages2) != 1 {
		t.Fatalf("expected 1 daily page row after second maintenance, got %d (err=%v)", len(pages2), err)
	}
	dims2, err := app.FindAllRecords("analytics_daily_dims")
	if err != nil || len(dims2) != len(dims1) {
		t.Fatalf("expected %d daily dim rows after second maintenance, got %d (err=%v)", len(dims1), len(dims2), err)
	}
	if got := pages2[0].GetString("updated"); got != pageUpdatedBefore {
		t.Fatalf("unchanged analytics_daily_pages row was rewritten: before=%q after=%q", pageUpdatedBefore, got)
	}
	if got := dims2[0].GetString("updated"); got != dimUpdatedBefore {
		t.Fatalf("unchanged analytics_daily_dims row was rewritten: before=%q after=%q", dimUpdatedBefore, got)
	}
	if changeCounterBefore >= 0 {
		var changeCounterAfter int64
		if err := app.DB().NewQuery("PRAGMA total_changes").Row(&changeCounterAfter); err == nil && changeCounterAfter != changeCounterBefore {
			t.Fatalf("expected zero SQLite write changes on no-op RunMaintenance, got delta=%d", changeCounterAfter-changeCounterBefore)
		}
	}

	// Adding a new event for that same past day must still update the aggregate row.
	insertEvent("v2", "/", "IT")
	time.Sleep(15 * time.Millisecond)
	eng.RunMaintenance()

	pages3, err := app.FindAllRecords("analytics_daily_pages")
	if err != nil || len(pages3) != 1 {
		t.Fatalf("expected 1 daily page row after update, got %d (err=%v)", len(pages3), err)
	}
	if pages3[0].GetInt("pageviews") != 2 || pages3[0].GetInt("unique_visitors") != 2 {
		t.Fatalf("expected updated pageviews=2 unique_visitors=2, got pv=%d uv=%d", pages3[0].GetInt("pageviews"), pages3[0].GetInt("unique_visitors"))
	}
}
