package appconfig

import (
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tests"

	"github.com/pocketcontext-labs/pocketcontext-core/appserver"
	"github.com/pocketcontext-labs/pocketcontext-sites/internal/pocketcontext/server"
	"github.com/pocketcontext-labs/pocketcontext-sites/internal/sitesruntime"
)

func TestHostedCustomDomainTwoOriginIsolation(t *testing.T) {
	const (
		primaryDomain = "sites-demo.example.test"
		customDomain  = "www.customer.example"
		ownerEmail    = "owner@example.test"
	)
	t.Setenv("DROP_DOMAIN", primaryDomain)
	t.Setenv("DROP_CUSTOM_DOMAIN", customDomain)

	app, err := tests.NewTestApp(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)

	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	owner := core.NewRecord(users)
	owner.SetEmail(ownerEmail)
	owner.SetPassword("a very strong synthetic password")
	owner.SetVerified(true)
	if err := app.Save(owner); err != nil {
		t.Fatal(err)
	}
	token, err := owner.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	projectDir := t.TempDir()
	cacheDir := t.TempDir()
	p := &appserver.Project{Dir: projectDir, DB: filepath.Join(projectDir, "sites.db"), Cache: cacheDir}
	server.RegisterDatabase(app, filepath.Join(root, "server.json"), filepath.Join(app.DataDir(), "data.db"))
	bindPublicGuards(app)
	if err := sitesruntime.Register(app, appserver.RegisterContext{Project: p, LivePath: filepath.Join(app.DataDir(), "data.db")}); err != nil {
		t.Fatal(err)
	}

	readerDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(readerDir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(readerDir, "index.html"), []byte("<!doctype html><title>Sites Studio</title><body>STUDIO_UI</body>"), 0o644); err != nil {
		t.Fatal(err)
	}

	hostedCfg := &appserver.HostedConfig{
		OwnerEmail:        ownerEmail,
		SendSignInCode:    func(string) error { return nil },
		IdentityLoginPath: "/api/drop/sign-in",
		IdentityLogin: &appserver.HostedIdentityLogin{
			Binding: appserver.HostedIdentityBinding{
				Issuer: "https://issuer.example", Audience: "sites-guest", Subject: "owner-1",
				Keys: map[string]*rsa.PublicKey{"active": {}},
			},
			AuthorizationURL: "https://issuer.example/oidc/authorize",
			TokenURL:         "https://issuer.example/oidc/token",
			RedirectURL:      "https://" + primaryDomain + "/",
		},
	}

	ts, err := Runtime.NewTestServer(app, appserver.TestServerOptions{
		Domain:            primaryDomain,
		PublicOnlyDomains: []string{customDomain},
		Cache:             cacheDir,
		Hosted:            true,
		MCP:               true,
		HostedConfig:      hostedCfg,
		ReaderDir:         readerDir,
		MCPHandler:        http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.OnTerminate().Trigger(&core.TerminateEvent{App: app}) })

	// Publish a static release through the authenticated primary origin API.
	pubBody := `{
		"op": "release.publish",
		"input": {
			"message": "Launch",
			"files": [
				{"path": "/index.html", "content": "<!doctype html><html><head><title>Customer</title></head><body><h1>Public Home</h1></body></html>"},
				{"path": "/about.html", "content": "<!doctype html><html><head><title>About</title></head><body><h1>About Us</h1></body></html>"},
				{"path": "/docs/index.html", "content": "<!doctype html><html><head><title>Docs</title></head><body><h1>Docs Directory</h1></body></html>"},
				{"path": "/404.html", "content": "<!doctype html><html><head><title>Not Found</title></head><body><h1>Custom 404</h1></body></html>"}
			]
		}
	}`
	pubReq := httptest.NewRequest(http.MethodPost, "https://"+primaryDomain+"/api/sites/write", strings.NewReader(pubBody))
	pubReq.Host = primaryDomain
	pubReq.Header.Set("Content-Type", "application/json")
	pubReq.Header.Set("Authorization", token)
	pubW := httptest.NewRecorder()
	ts.Public().ServeHTTP(pubW, pubReq)
	if pubW.Code != http.StatusOK {
		t.Fatalf("publish release failed: %d %s", pubW.Code, pubW.Body.String())
	}

	// Configure exact and wildcard trailing-slash redirects.
	for _, rBody := range []string{
		`{"op":"redirect.upsert","input":{"source_path":"/guide/","destination":"/docs/","status_code":301}}`,
		`{"op":"redirect.upsert","input":{"source_path":"/use-cases/*","destination":"/docs/","status_code":301}}`,
	} {
		rReq := httptest.NewRequest(http.MethodPost, "https://"+primaryDomain+"/api/sites/write", strings.NewReader(rBody))
		rReq.Host = primaryDomain
		rReq.Header.Set("Content-Type", "application/json")
		rReq.Header.Set("Authorization", token)
		rW := httptest.NewRecorder()
		ts.Public().ServeHTTP(rW, rReq)
		if rW.Code != http.StatusOK {
			t.Fatalf("redirect upsert failed: %d %s", rW.Code, rW.Body.String())
		}
	}

	// 1. Custom domain serves the published static site (including trailing-slash directory URLs,
	//    trailing-slash redirects, custom 404.html, and /_s/m.js), never Studio UI.
	homeW := httptest.NewRecorder()
	homeReq := httptest.NewRequest(http.MethodGet, "https://"+customDomain+"/", nil)
	homeReq.Host = customDomain
	ts.Public().ServeHTTP(homeW, homeReq)
	if homeW.Code != http.StatusOK || !strings.Contains(homeW.Body.String(), "Public Home") || strings.Contains(homeW.Body.String(), "STUDIO_UI") {
		t.Fatalf("custom domain /: code=%d body=%q", homeW.Code, homeW.Body.String())
	}

	aboutW := httptest.NewRecorder()
	aboutReq := httptest.NewRequest(http.MethodGet, "https://"+customDomain+"/about", nil)
	aboutReq.Host = customDomain
	ts.Public().ServeHTTP(aboutW, aboutReq)
	if aboutW.Code != http.StatusOK || !strings.Contains(aboutW.Body.String(), "About Us") {
		t.Fatalf("custom domain /about: code=%d body=%q", aboutW.Code, aboutW.Body.String())
	}

	for _, dirPath := range []string{"/docs", "/docs/"} {
		dirW := httptest.NewRecorder()
		dirReq := httptest.NewRequest(http.MethodGet, "https://"+customDomain+dirPath, nil)
		dirReq.Host = customDomain
		ts.Public().ServeHTTP(dirW, dirReq)
		if dirW.Code != http.StatusOK || !strings.Contains(dirW.Body.String(), "Docs Directory") {
			t.Fatalf("custom domain %s: code=%d body=%q", dirPath, dirW.Code, dirW.Body.String())
		}
	}

	for _, redirPath := range []string{"/guide/", "/use-cases/", "/use-cases/foo"} {
		rdW := httptest.NewRecorder()
		rdReq := httptest.NewRequest(http.MethodGet, "https://"+customDomain+redirPath, nil)
		rdReq.Host = customDomain
		ts.Public().ServeHTTP(rdW, rdReq)
		if rdW.Code != http.StatusMovedPermanently || rdW.Header().Get("Location") != "/docs/" {
			t.Fatalf("custom domain redirect %s: code=%d loc=%q", redirPath, rdW.Code, rdW.Header().Get("Location"))
		}
	}

	missW := httptest.NewRecorder()
	missReq := httptest.NewRequest(http.MethodGet, "https://"+customDomain+"/missing/", nil)
	missReq.Host = customDomain
	ts.Public().ServeHTTP(missW, missReq)
	if missW.Code != http.StatusNotFound || !strings.Contains(missW.Body.String(), "Custom 404") {
		t.Fatalf("custom domain /missing/: code=%d body=%q", missW.Code, missW.Body.String())
	}

	mjsW := httptest.NewRecorder()
	mjsReq := httptest.NewRequest(http.MethodGet, "https://"+customDomain+"/_s/m.js", nil)
	mjsReq.Host = customDomain
	ts.Public().ServeHTTP(mjsW, mjsReq)
	if mjsW.Code != http.StatusOK {
		t.Fatalf("custom domain /_s/m.js: code=%d", mjsW.Code)
	}

	// 2. Custom domain returns neutral 404 with zero PocketContext brand strings for all MCP/OAuth/bundle/admin routes.
	blocked := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/mcp", ""},
		{http.MethodPost, "/mcp", "{}"},
		{http.MethodDelete, "/mcp", ""},
		{http.MethodGet, "/.well-known/oauth-protected-resource", ""},
		{http.MethodGet, "/.well-known/oauth-protected-resource/mcp", ""},
		{http.MethodGet, "/.well-known/oauth-authorization-server", ""},
		{http.MethodGet, "/.well-known/drop/wake", ""},
		{http.MethodGet, "/oauth/authorize", ""},
		{http.MethodPost, "/oauth/register", `{"redirect_uris":["https://client.example/cb"]}`},
		{http.MethodPost, "/oauth/token", ""},
		{http.MethodGet, "/oauth/connections", ""},
		{http.MethodGet, "/oauth/app.js", ""},
		{http.MethodGet, "/bundle", ""},
		{http.MethodGet, "/bundle/", ""},
		{http.MethodGet, "/bundle/login", ""},
		{http.MethodGet, "/bundle/login.js", ""},
		{http.MethodGet, "/api/", ""},
		{http.MethodGet, "/api/bundle/auth-mode", ""},
		{http.MethodGet, "/api/bundle/instance", ""},
		{http.MethodGet, "/api/context/maintenance", ""},
		{http.MethodGet, "/api/context/maintenance/", ""},
		{http.MethodGet, "/mcp/", ""},
		{http.MethodGet, "/docs//", ""},
		{http.MethodPost, "/api/sites/read", `{"op":"workspace.info"}`},
		{http.MethodGet, "/api/drop/sign-in", ""},
		{http.MethodPost, "/api/drop/sign-in", `{"code":"a","state":"b"}`},
		{http.MethodPost, "/api/collections/users/request-otp", `{"email":"owner@example.test"}`},
		{http.MethodPost, "/api/collections/users/auth-with-otp-code", `{"otpId":"a","code":"123456"}`},
		{http.MethodGet, "/_/", ""},
		{http.MethodGet, "/_", ""},
	}
	for _, tc := range blocked {
		req := httptest.NewRequest(tc.method, "https://"+customDomain+tc.path, strings.NewReader(tc.body))
		req.Host = customDomain
		if tc.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		ts.Public().ServeHTTP(w, req)
		if w.Code != http.StatusNotFound {
			t.Fatalf("custom domain %s %s: status=%d, want 404 (body=%q)", tc.method, tc.path, w.Code, w.Body.String())
		}
		if strings.Contains(strings.ToLower(w.Body.String()), "pocketcontext") {
			t.Fatalf("custom domain %s %s leaked brand in body: %q", tc.method, tc.path, w.Body.String())
		}
		if w.Header().Get("WWW-Authenticate") != "" {
			t.Fatalf("custom domain %s %s leaked WWW-Authenticate: %q", tc.method, tc.path, w.Header().Get("WWW-Authenticate"))
		}
		for k, vals := range w.Header() {
			if strings.Contains(strings.ToLower(k), "pocketcontext") {
				t.Fatalf("custom domain %s %s leaked brand in header key %q", tc.method, tc.path, k)
			}
			for _, v := range vals {
				if strings.Contains(strings.ToLower(v), "pocketcontext") {
					t.Fatalf("custom domain %s %s leaked brand in header %s=%q", tc.method, tc.path, k, v)
				}
			}
		}
	}

	// 3. Primary Drop domain keeps Studio UI, OAuth discovery, MCP, and federated sign-in working normally,
	//    while never serving public site pages.
	studioW := httptest.NewRecorder()
	studioReq := httptest.NewRequest(http.MethodGet, "https://"+primaryDomain+"/", nil)
	studioReq.Host = primaryDomain
	ts.Public().ServeHTTP(studioW, studioReq)
	if studioW.Code != http.StatusOK || !strings.Contains(studioW.Body.String(), "STUDIO_UI") {
		t.Fatalf("primary /: code=%d body=%q", studioW.Code, studioW.Body.String())
	}

	primaryAboutW := httptest.NewRecorder()
	primaryAboutReq := httptest.NewRequest(http.MethodGet, "https://"+primaryDomain+"/about", nil)
	primaryAboutReq.Host = primaryDomain
	ts.Public().ServeHTTP(primaryAboutW, primaryAboutReq)
	if primaryAboutW.Code != http.StatusNotFound {
		t.Fatalf("primary /about should return 404, got %d", primaryAboutW.Code)
	}

	prW := httptest.NewRecorder()
	prReq := httptest.NewRequest(http.MethodGet, "https://"+primaryDomain+"/.well-known/oauth-protected-resource/mcp", nil)
	prReq.Host = primaryDomain
	ts.Public().ServeHTTP(prW, prReq)
	if prW.Code != http.StatusOK {
		t.Fatalf("primary protected-resource = %d %s", prW.Code, prW.Body.String())
	}
	var pr map[string]any
	if err := json.Unmarshal(prW.Body.Bytes(), &pr); err != nil {
		t.Fatal(err)
	}
	if pr["resource"] != "https://"+primaryDomain+"/mcp" || pr["resource_name"] != "PocketContext Sites" {
		t.Fatalf("unexpected primary protected-resource: %+v", pr)
	}

	asW := httptest.NewRecorder()
	asReq := httptest.NewRequest(http.MethodGet, "https://"+primaryDomain+"/.well-known/oauth-authorization-server", nil)
	asReq.Host = primaryDomain
	ts.Public().ServeHTTP(asW, asReq)
	if asW.Code != http.StatusOK || !strings.Contains(asW.Body.String(), `"issuer":"https://`+primaryDomain+`"`) {
		t.Fatalf("primary auth-server = %d %s", asW.Code, asW.Body.String())
	}

	authzW := httptest.NewRecorder()
	authzReq := httptest.NewRequest(http.MethodGet, "https://"+primaryDomain+"/oauth/authorize", nil)
	authzReq.Host = primaryDomain
	ts.Public().ServeHTTP(authzW, authzReq)
	if authzW.Code != http.StatusBadRequest {
		t.Fatalf("primary /oauth/authorize = %d, want 400", authzW.Code)
	}

	mcpW := httptest.NewRecorder()
	mcpReq := httptest.NewRequest(http.MethodPost, "https://"+primaryDomain+"/mcp", strings.NewReader("{}"))
	mcpReq.Host = primaryDomain
	ts.Public().ServeHTTP(mcpW, mcpReq)
	if mcpW.Code != http.StatusUnauthorized || !strings.Contains(mcpW.Header().Get("WWW-Authenticate"), "https://"+primaryDomain+"/.well-known/oauth-protected-resource/mcp") {
		t.Fatalf("primary /mcp = %d hdr=%q", mcpW.Code, mcpW.Header().Get("WWW-Authenticate"))
	}

	idW := httptest.NewRecorder()
	idReq := httptest.NewRequest(http.MethodGet, "https://"+primaryDomain+"/api/drop/sign-in", nil)
	idReq.Host = primaryDomain
	ts.Public().ServeHTTP(idW, idReq)
	if idW.Code != http.StatusSeeOther {
		t.Fatalf("primary /api/drop/sign-in = %d, want 303", idW.Code)
	}
}
