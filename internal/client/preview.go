package client

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"io/fs"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/pocketcontext-labs/pocketcontext-core/appserver"

	assets "github.com/pocketcontext-labs/pocketcontext-sites"
	"github.com/pocketcontext-labs/pocketcontext-sites/internal/appconfig"
	"github.com/pocketcontext-labs/pocketcontext-sites/internal/sitesruntime"
)

const defaultPreviewAddr = "127.0.0.1:8108"

var (
	previewFormPath          = regexp.MustCompile(`^/_s/forms/[a-z0-9]+(?:-[a-z0-9]+)*$`)
	previewFormChallengePath = regexp.MustCompile(`^/_s/forms/[a-z0-9]+(?:-[a-z0-9]+)*/challenge$`)
	previewUploadPath        = regexp.MustCompile(`^/api/sites/upload/[A-Za-z0-9_-]{32}$`)
	previewMediaPath  = regexp.MustCompile(`^/api/sites/media/[A-Za-z0-9_-]{1,64}$`)
	previewBlobPath   = regexp.MustCompile(`^/api/sites/blob/[0-9a-f]{64}$`)
)

type previewConfig struct {
	Host string
	Addr string
}

func parsePreviewConfig(a *args, projectPort int) (*previewConfig, error) {
	hasHost := a.has("preview-host")
	hasAddr := a.has("preview-addr")
	if !hasHost && !hasAddr {
		return nil, nil
	}
	if !hasHost {
		return nil, fail(2, "--preview-addr requires --preview-host")
	}
	if a.has("domain") || a.bools["headless"] || a.bools["hosted"] || a.bools["mcp"] || a.has("ui-dev") || a.bools["public-ui-dev"] || a.has("dev-http-address") {
		return nil, fail(2, "--preview-host is local-only and cannot be combined with --domain, --headless, --hosted, --mcp, or --ui-dev")
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(a.flags["preview-host"]), "."))
	if host == "" {
		return nil, fail(2, "--preview-host requires a hostname (e.g. xxx.trycloudflare.com or localhost)")
	}
	if host != "localhost" && host != "127.0.0.1" {
		if err := appserver.ValidateHTTPSDomain(host); err != nil {
			return nil, fail(2, "--preview-host %v", err)
		}
	}
	addr := strings.TrimSpace(a.flags["preview-addr"])
	if addr == "" {
		addr = defaultPreviewAddr
	}
	if err := appserver.ValidateDevHTTPAddress(addr); err != nil {
		return nil, fail(2, "--preview-addr %v", err)
	}
	_, portStr, _ := net.SplitHostPort(addr)
	if portNum, _ := strconv.Atoi(portStr); portNum == projectPort {
		return nil, fail(2, "--preview-addr port (%d) must differ from the project port (%d)", portNum, projectPort)
	}
	return &previewConfig{Host: host, Addr: addr}, nil
}

func previewScheme(host string) string {
	if host == "localhost" || host == "127.0.0.1" {
		return "http"
	}
	return "https"
}

func previewBaseURL(cfg *previewConfig) string {
	scheme := previewScheme(cfg.Host)
	if scheme == "http" {
		_, port, _ := net.SplitHostPort(cfg.Addr)
		return fmt.Sprintf("http://%s:%s", cfg.Host, port)
	}
	return "https://" + cfg.Host
}

func newSingleOriginPreviewHandler(cfg *previewConfig, projectPort int) (http.Handler, error) {
	rawIndex, err := fs.ReadFile(assets.Assets, "ui/dist/index.html")
	if err != nil {
		return nil, fmt.Errorf("embedded reader UI missing: %w", err)
	}
	// Mount the embedded admin SPA under /_/ without colliding with any site /assets/* files.
	adminIndex := bytes.ReplaceAll(rawIndex, []byte(`"/assets/`), []byte(`"/_/assets/`))
	adminIndex = bytes.ReplaceAll(adminIndex, []byte(`'/assets/`), []byte(`'/_/assets/`))

	apiTarget, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", projectPort))
	siteTarget, _ := url.Parse(fmt.Sprintf("http://localhost:%d", projectPort))

	keyHeader := appconfig.Identity.LocalKeyHeader
	apiProxy := newLoopbackProxy(apiTarget, fmt.Sprintf("127.0.0.1:%d", projectPort), keyHeader, true)
	siteProxy := newLoopbackProxy(siteTarget, fmt.Sprintf("localhost:%d", projectPort), keyHeader, false)

	loginPageHTML := previewLoginHTML()
	loginPageJS := previewLoginJS()

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !previewHostMatches(r.Host, cfg.Host) {
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "Unexpected host.", http.StatusForbidden)
			return
		}
		if !previewOriginMatches(r.Header.Get("Origin"), cfg.Host) {
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "Unexpected origin.", http.StatusForbidden)
			return
		}

		// Reject uncleaned or escaped traversal paths before routing.
		escaped := strings.ToLower(r.URL.EscapedPath())
		reqPath := r.URL.Path
		if reqPath == "" {
			reqPath = "/"
		}
		if reqPath != "/" && reqPath != "/_/" && reqPath != path.Clean(reqPath) && reqPath != path.Clean(reqPath)+"/" {
			w.Header().Set("Cache-Control", "no-store")
			http.NotFound(w, r)
			return
		}
		if strings.Contains(reqPath, "\\") || strings.Contains(escaped, "%2f") || strings.Contains(escaped, "%5c") {
			w.Header().Set("Cache-Control", "no-store")
			http.NotFound(w, r)
			return
		}

		// 1. Admin UI & single-use login under /_/
		if reqPath == "/_" {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				http.Error(w, "Method not allowed.", http.StatusMethodNotAllowed)
				return
			}
			http.Redirect(w, r, "/_/", http.StatusFound)
			return
		}
		if reqPath == "/_/" {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				http.Error(w, "Method not allowed.", http.StatusMethodNotAllowed)
				return
			}
			writeAdminHeaders(w)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			if r.Method == http.MethodGet {
				_, _ = w.Write(adminIndex)
			}
			return
		}
		if strings.HasPrefix(reqPath, "/_/assets/") {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				http.Error(w, "Method not allowed.", http.StatusMethodNotAllowed)
				return
			}
			name := strings.TrimPrefix(reqPath, "/_/assets/")
			if !appserver.ReaderAssetName(name) {
				http.NotFound(w, r)
				return
			}
			data, err := fs.ReadFile(assets.Assets, "ui/dist/assets/"+name)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", sitesruntime.DetectContentType(name, data))
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.WriteHeader(http.StatusOK)
			if r.Method == http.MethodGet {
				_, _ = w.Write(data)
			}
			return
		}
		if reqPath == "/_/login" || reqPath == "/_/login.js" {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				http.Error(w, "Method not allowed.", http.StatusMethodNotAllowed)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'")
			if reqPath == "/_/login" {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.WriteHeader(http.StatusOK)
				if r.Method == http.MethodGet {
					_, _ = w.Write([]byte(loginPageHTML))
				}
				return
			}
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			if r.Method == http.MethodGet {
				_, _ = w.Write([]byte(loginPageJS))
			}
			return
		}
		if strings.HasPrefix(reqPath, "/_/") {
			w.Header().Set("Cache-Control", "no-store")
			http.NotFound(w, r)
			return
		}

		// 2. Allowlisted authenticated Admin/App APIs -> 127.0.0.1:<projectPort>
		if reqPath == "/api" || strings.HasPrefix(reqPath, "/api/") {
			if !isPreviewAllowedAPI(r.Method, reqPath) {
				w.Header().Set("Cache-Control", "no-store")
				http.NotFound(w, r)
				return
			}
			apiProxy.ServeHTTP(w, r)
			return
		}

		// 3. Block internal/reserved system prefixes on preview origin.
		if reqPath == "/bundle" || strings.HasPrefix(reqPath, "/bundle/") ||
			reqPath == "/oauth" || strings.HasPrefix(reqPath, "/oauth/") ||
			reqPath == "/mcp" || strings.HasPrefix(reqPath, "/mcp/") ||
			reqPath == "/.well-known" || strings.HasPrefix(reqPath, "/.well-known/") ||
			reqPath == "/internal" || strings.HasPrefix(reqPath, "/internal/") {
			w.Header().Set("Cache-Control", "no-store")
			http.NotFound(w, r)
			return
		}

		// 4. First-party public site endpoints (/_s/m.js, POST /_s/e, GET /_s/forms/{slug}/challenge, POST /_s/forms/{slug})
		if reqPath == "/_s" || strings.HasPrefix(reqPath, "/_s/") {
			allowed := (reqPath == "/_s/m.js" && (r.Method == http.MethodGet || r.Method == http.MethodHead)) ||
				(reqPath == "/_s/e" && r.Method == http.MethodPost) ||
				(previewFormChallengePath.MatchString(reqPath) && r.Method == http.MethodGet) ||
				(previewFormPath.MatchString(reqPath) && r.Method == http.MethodPost)
			if !allowed {
				w.Header().Set("Cache-Control", "no-store")
				http.NotFound(w, r)
				return
			}
			siteProxy.ServeHTTP(w, r)
			return
		}

		// 5. Public static site files, clean URLs, redirects, custom 404.html -> localhost:<projectPort>
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "Method not allowed.", http.StatusMethodNotAllowed)
			return
		}
		siteProxy.ServeHTTP(w, r)
	}), nil
}

func newLoopbackProxy(target *url.URL, upstreamHost, keyHeader string, isAPI bool) *httputil.ReverseProxy {
	p := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.Host = upstreamHost
			// Never forward local management credentials from external preview traffic.
			pr.Out.Header.Del(keyHeader)
			// After preview-boundary Host/Origin validation, normalize Origin for the loopback hop.
			if pr.In.Header.Get("Origin") != "" {
				pr.Out.Header.Set("Origin", "http://"+upstreamHost)
			}
		},
		Transport: &http.Transport{
			DialContext:           (&net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			ResponseHeaderTimeout: 60 * time.Second,
			IdleConnTimeout:       60 * time.Second,
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "Local preview upstream unavailable.", http.StatusBadGateway)
		},
	}
	if isAPI {
		// Ensure SSE (/api/realtime) flushes immediately.
		p.FlushInterval = -1
	}
	return p
}

func isPreviewAllowedAPI(method, p string) bool {
	if method == http.MethodPut {
		return previewUploadPath.MatchString(p)
	}
	if method == http.MethodGet || method == http.MethodHead {
		switch p {
		case "/api/bundle/auth-mode",
			"/api/context/schema",
			"/api/realtime",
			"/api/sites/portable-backup",
			"/api/sites/wake-status",
			"/api/sites/wake-webhook":
			return true
		}
		return previewMediaPath.MatchString(p) || previewBlobPath.MatchString(p)
	}
	if method == http.MethodPost {
		switch p {
		case "/api/bundle/redeem",
			"/api/collections/users/auth-with-password",
			"/api/collections/users/auth-refresh",
			"/api/context/query",
			"/api/context/search",
			"/api/realtime",
			"/api/sites/read",
			"/api/sites/write",
			"/api/sites/agent-write",
			"/api/sites/media",
			"/api/sites/wake-token",
			"/api/sites/wake-test",
			"/api/sites/wake-webhook",
			"/api/sites/wake-webhook-test":
			return true
		}
	}
	return false
}

func previewHostMatches(reqHost, wantHost string) bool {
	h := strings.ToLower(strings.TrimSpace(reqHost))
	if idx := strings.LastIndex(h, ":"); idx > 0 && !strings.Contains(h[idx:], "]") {
		h = h[:idx]
	}
	h = strings.TrimSuffix(h, ".")
	return h == wantHost
}

func previewOriginMatches(origin, wantHost string) bool {
	origin = strings.TrimSpace(origin)
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if wantHost == "localhost" || wantHost == "127.0.0.1" {
		if u.Scheme != "http" && u.Scheme != "https" {
			return false
		}
	} else if u.Scheme != "https" {
		return false
	}
	return previewHostMatches(u.Host, wantHost)
}

func writeAdminHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
}

func previewLoginHTML() string {
	return `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>` +
		html.EscapeString(appconfig.Identity.DisplayName) + ` preview sign-in</title></head>` +
		`<body><p id="status">Signing in…</p><script src="/_/login.js"></script></body></html>`
}

func previewLoginJS() string {
	key := appconfig.Identity.ReaderStorageKey
	return `(async () => {
  const status = document.getElementById("status");
  const code = location.hash.slice(1);
  history.replaceState(null, "", "/_/login");
  try {
    const response = await fetch("/api/bundle/redeem", {method: "POST", headers: {"Content-Type": "application/json"}, body: JSON.stringify({code})});
    const data = await response.json();
    if (!response.ok) throw new Error(data.message || "Sign-in failed.");
    localStorage.setItem("` + key + `", JSON.stringify({token: data.token, record: data.record}));
    location.replace("/_/");
  } catch (error) {
    status.textContent = error.message + " Sign in with your project password at /_/ or generate a fresh login-code.";
  }
})();`
}

func startSingleOriginPreviewService(p *appserver.Project, cfg *previewConfig) func(context.Context) error {
	return func(ctx context.Context) error {
		handler, err := newSingleOriginPreviewHandler(cfg, p.Config.Port)
		if err != nil {
			return err
		}
		ln, err := net.Listen("tcp", cfg.Addr)
		if err != nil {
			return fmt.Errorf("preview listen %s: %w", cfg.Addr, err)
		}
		srv := &http.Server{
			Handler:           handler,
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       120 * time.Second,
		}
		base := previewBaseURL(cfg)
		signInLine := base + "/_/  (sign in with project password)"
		if data, err := appserver.LocalCall(p, "/api/bundle/login-code", map[string]any{"ttl": 120}); err == nil {
			if code, _ := data["code"].(string); code != "" {
				signInLine = base + "/_/login#" + code + "  (valid 2 min; or password at /_/)"
			}
		}
		fmt.Fprintf(os.Stderr,
			"pocketcontext-sites local preview ready (single-origin /_/ is local preview only; Drop stays 2-origin):\n"+
				"  Listen:   http://%s\n"+
				"  Public:   %s/\n"+
				"  Admin:    %s/_/\n"+
				"  Sign-in:  %s\n",
			cfg.Addr, base, base, signInLine,
		)

		errCh := make(chan error, 1)
		go func() {
			if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- err
				return
			}
			errCh <- nil
		}()

		select {
		case <-ctx.Done():
			shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = srv.Shutdown(shutCtx)
			return <-errCh
		case err := <-errCh:
			return err
		}
	}
}
