package sitesruntime

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/hook"
	"golang.org/x/time/rate"
)

type ipLimiter struct {
	mu      sync.Mutex
	entries map[string]*rate.Limiter
	every   rate.Limit
	burst   int
}

func newIPLimiter(every time.Duration, burst int) *ipLimiter {
	return &ipLimiter{entries: map[string]*rate.Limiter{}, every: rate.Every(every), burst: burst}
}

func (l *ipLimiter) allow(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.entries) > 4096 {
		l.entries = map[string]*rate.Limiter{}
	}
	lim, ok := l.entries[host]
	if !ok {
		lim = rate.NewLimiter(l.every, l.burst)
		l.entries[host] = lim
	}
	return lim.Allow()
}

// bindCustomDomainGuard strictly separates the two origins:
//   - Host == DROP_CUSTOM_DOMAIN: serves ONLY public static site files, redirects,
//     custom 404.html, /_s/m.js, POST /_s/e, and POST /_s/forms/{slug}.
//     Studio UI, Vite dev routes, /api/*, /_/*, /bundle/*, /mcp, /oauth/* return neutral 404.
//   - Host == DROP_DOMAIN (Studio origin): rejects /_s/* and lets Studio UI + APIs + MCP proceed.
func bindCustomDomainGuard(e *core.ServeEvent, projectDir string) {
	analyticsLim := newIPLimiter(500*time.Millisecond, 30)
	formChallengeLim := newIPLimiter(2*time.Second, 15)
	formMinLim := newIPLimiter(12*time.Second, 5)
	formHourLim := newIPLimiter(3*time.Minute, 20)

	e.Router.Bind(&hook.Handler[*core.RequestEvent]{
		Id:       "sitesCustomDomainGuard",
		Priority: -1100,
		Func: func(re *core.RequestEvent) error {
			reqPath := re.Request.URL.Path
			if !IsCustomDomainRequest(re.Request) {
				// Strictly restrict the private Studio origin to Studio UI and API/MCP/auth routes.
				// Public site paths, /_s/*, and unknown paths (e.g. /status, /ready) return 404.
				if !isStudioAllowedPath(reqPath) {
					return writeNeutralNotFound(re)
				}
				return re.Next()
			}

			// Custom domain is strictly dedicated to the public static site + /_s/*.
			if reqPath == "/up" {
				re.Response.Header().Set("Cache-Control", "no-store")
				re.Response.WriteHeader(http.StatusOK)
				return nil
			}
			if isReservedCustomDomainPath(reqPath) {
				return writeNeutralNotFound(re)
			}

			// Reserved first-party endpoints: /_s/m.js, POST /_s/e, POST /_s/forms/{slug}.
			if reqPath == "/_s/m.js" {
				if re.Request.Method != http.MethodGet && re.Request.Method != http.MethodHead {
					return re.Error(http.StatusMethodNotAllowed, "Method not allowed.", nil)
				}
				re.Response.Header().Set("Content-Type", "application/javascript; charset=utf-8")
				re.Response.Header().Set("Cache-Control", "public, max-age=3600")
				re.Response.Header().Set("X-Content-Type-Options", "nosniff")
				re.Response.WriteHeader(http.StatusOK)
				if re.Request.Method == http.MethodGet {
					_, _ = re.Response.Write([]byte(analyticsScriptJS))
				}
				return nil
			}
			if reqPath == "/_s/e" {
				if re.Request.Method != http.MethodPost {
					return re.Error(http.StatusMethodNotAllowed, "Method not allowed.", nil)
				}
				return handlePublicAnalyticsIngest(re, analyticsLim)
			}
			if strings.HasPrefix(reqPath, "/_s/forms/") {
				if strings.HasSuffix(reqPath, "/challenge") {
					if re.Request.Method != http.MethodGet {
						return re.Error(http.StatusMethodNotAllowed, "Method not allowed.", nil)
					}
					slug := strings.TrimSuffix(strings.TrimPrefix(reqPath, "/_s/forms/"), "/challenge")
					return handlePublicFormChallenge(re, slug, formChallengeLim)
				}
				if re.Request.Method != http.MethodPost {
					return re.Error(http.StatusMethodNotAllowed, "Method not allowed.", nil)
				}
				slug := strings.TrimPrefix(reqPath, "/_s/forms/")
				return handlePublicFormSubmission(re, slug, formMinLim, formHourLim)
			}
			if reqPath == "/_s" || strings.HasPrefix(reqPath, "/_s/") {
				return writeNeutralNotFound(re)
			}

			if re.Request.Method != http.MethodGet && re.Request.Method != http.MethodHead {
				return re.Error(http.StatusMethodNotAllowed, "Method not allowed.", nil)
			}
			return servePublicStaticSite(re, projectDir)
		},
	})
}

var uiDevMode atomic.Bool

// SetUIDevMode permits Vite dev module paths (/src/*, /node_modules/*, /@id/*, /@fs/*)
// on the private Studio origin ONLY during explicit --ui-dev sessions.
func SetUIDevMode(active bool) {
	uiDevMode.Store(active)
}

func isStudioAllowedPath(p string) bool {
	if p == "/" || p == "/up" {
		return true
	}
	if uiDevMode.Load() {
		if p == "/index.html" ||
			strings.HasPrefix(p, "/src/") ||
			strings.HasPrefix(p, "/node_modules/") ||
			strings.HasPrefix(p, "/@id/") ||
			strings.HasPrefix(p, "/@fs/") {
			return true
		}
	}
	return strings.HasPrefix(p, "/assets/") || isReservedCustomDomainPath(p)
}

func isReservedCustomDomainPath(p string) bool {
	return p == "/api" || strings.HasPrefix(p, "/api/") ||
		p == "/oauth" || strings.HasPrefix(p, "/oauth/") ||
		p == "/bundle" || strings.HasPrefix(p, "/bundle/") ||
		p == "/_" || strings.HasPrefix(p, "/_/") ||
		p == "/.well-known" || strings.HasPrefix(p, "/.well-known/") ||
		p == "/mcp" || strings.HasPrefix(p, "/mcp/") ||
		p == "/__ui_hmr" || strings.HasPrefix(p, "/@vite/") || strings.HasPrefix(p, "/@react-refresh")
}

func writeNeutralNotFound(re *core.RequestEvent) error {
	re.Response.Header().Set("Cache-Control", "no-store")
	re.Response.Header().Set("Content-Type", "text/plain; charset=utf-8")
	re.Response.WriteHeader(http.StatusNotFound)
	_, err := re.Response.Write([]byte("404 page not found\n"))
	return err
}

func handlePublicAnalyticsIngest(re *core.RequestEvent, lim *ipLimiter) error {
	re.Response.Header().Set("Cache-Control", "no-store")
	if !lim.allow(extractClientIP(re.Request)) {
		re.Response.WriteHeader(http.StatusNoContent)
		return nil
	}
	if origin := strings.TrimSpace(re.Request.Header.Get("Origin")); origin != "" {
		if u, err := url.Parse(origin); err != nil || !strings.EqualFold(u.Host, re.Request.Host) {
			return re.ForbiddenError("Cross-origin analytics denied.", nil)
		}
	}
	var payload struct {
		Type        string         `json:"t"`
		Name        string         `json:"n"`
		Path        string         `json:"p"`
		Referrer    string         `json:"r"`
		UTMSource   string         `json:"us"`
		UTMMedium   string         `json:"um"`
		UTMCampaign string         `json:"uc"`
		DurationMs  int            `json:"d"`
		Props       map[string]any `json:"pr"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(re.Response, re.Request.Body, MaxAnalyticsBodyBytes)).Decode(&payload); err != nil {
		re.Response.WriteHeader(http.StatusBadRequest)
		return nil
	}
	evType := payload.Type
	if evType != "pageview" && evType != "event" && evType != "duration" {
		re.Response.WriteHeader(http.StatusNoContent)
		return nil
	}
	if eng := getAnalyticsEngine(re.App); eng != nil {
		eng.RecordFromRequest(re.Request, evType, payload.Name, payload.Path, payload.Referrer, payload.UTMSource, payload.UTMMedium, payload.UTMCampaign, payload.DurationMs, payload.Props)
	}
	re.Response.WriteHeader(http.StatusNoContent)
	return nil
}

func servePublicStaticSite(re *core.RequestEvent, projectDir string) error {
	reqPath := re.Request.URL.Path
	if reqPath == "" {
		reqPath = "/"
	}

	// 1. Check enabled redirect rules first.
	if dest, code, ok := matchSiteRedirect(re.App, reqPath); ok {
		re.Response.Header().Set("Cache-Control", "public, max-age=60")
		return re.Redirect(code, dest)
	}

	settings := getSettings(re.App)
	if settings.ActiveReleaseID == "" {
		re.Response.Header().Set("Cache-Control", "no-store")
		re.Response.Header().Set("Content-Type", "text/html; charset=utf-8")
		re.Response.WriteHeader(http.StatusOK)
		if re.Request.Method == http.MethodGet {
			_, _ = re.Response.Write([]byte(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Site ready</title><style>body{font-family:system-ui,-apple-system,sans-serif;max-width:520px;margin:14vh auto;padding:24px;color:#182026;line-height:1.6}code{background:#f1f5f9;padding:2px 6px;border-radius:4px}</style></head><body><h1>Your PocketContext Site is ready</h1><p>Publish your first release through your connected AI agent via MCP to go live on this domain.</p></body></html>`))
		}
		return nil
	}

	relRec, err := re.App.FindRecordById("site_releases", settings.ActiveReleaseID)
	if err != nil {
		return writeNeutralNotFound(re)
	}
	relVer := relRec.GetInt("version")

	// 2. Resolve static file (exact match, then clean URLs).
	fileRec := resolveReleaseFile(re.App, settings.ActiveReleaseID, reqPath, settings.CleanURLs)
	statusCode := http.StatusOK
	if fileRec == nil {
		// Try custom /404.html from active release.
		fileRec, _ = re.App.FindFirstRecordByFilter("site_files", "release_id = {:r} && path = '/404.html'", dbx.Params{"r": settings.ActiveReleaseID})
		if fileRec == nil {
			return writeNeutralNotFound(re)
		}
		statusCode = http.StatusNotFound
	}

	shaHex := fileRec.GetString("sha256")
	ct := fileRec.GetString("content_type")
	if ct == "" {
		ct = "application/octet-stream"
	}
	isHTML := fileRec.GetBool("is_html") || isHTMLContentType(ct)
	injectAnalytics := isHTML && statusCode == http.StatusOK && settings.AnalyticsEnabled && settings.AnalyticsInjectScript

	etag := fmt.Sprintf(`"v%d-%s"`, relVer, shaHex[:12])
	if injectAnalytics {
		etag = fmt.Sprintf(`"v%d-%s-a%s"`, relVer, shaHex[:12], analyticsScriptVersion)
	}

	re.Response.Header().Set("ETag", etag)
	re.Response.Header().Set("X-Content-Type-Options", "nosniff")
	re.Response.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
	if statusCode == http.StatusNotFound {
		re.Response.Header().Set("Cache-Control", "no-store")
	} else if isHTML {
		re.Response.Header().Set("Cache-Control", "public, max-age=0, must-revalidate")
	} else if hashedAssetRe.MatchString(fileRec.GetString("path")) {
		re.Response.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		re.Response.Header().Set("Cache-Control", "public, max-age=60, must-revalidate")
	}

	if statusCode == http.StatusOK && re.Request.Header.Get("If-None-Match") == etag {
		re.Response.WriteHeader(http.StatusNotModified)
		return nil
	}

	data, err := loadBlob(re.Request.Context(), re.App, projectDir, shaHex)
	if err != nil {
		return writeNeutralNotFound(re)
	}
	if injectAnalytics && len(data) <= 2<<20 {
		data = injectAnalyticsScript(data)
	}

	re.Response.Header().Set("Content-Type", ct)
	re.Response.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
	re.Response.WriteHeader(statusCode)
	if re.Request.Method == http.MethodHead {
		return nil
	}
	_, err = re.Response.Write(data)
	return err
}

func resolveReleaseFile(app core.App, releaseID, reqPath string, cleanURLs bool) *core.Record {
	lookup := func(p string) *core.Record {
		rec, err := app.FindFirstRecordByFilter("site_files", "release_id = {:r} && path = {:p}", dbx.Params{"r": releaseID, "p": p})
		if err != nil {
			return nil
		}
		return rec
	}
	if reqPath == "/" {
		return lookup("/index.html")
	}
	if rec := lookup(reqPath); rec != nil {
		return rec
	}
	if cleanURLs {
		trimmed := strings.TrimSuffix(reqPath, "/")
		if rec := lookup(trimmed + ".html"); rec != nil {
			return rec
		}
		if rec := lookup(trimmed + "/index.html"); rec != nil {
			return rec
		}
	}
	return nil
}

func matchSiteRedirect(app core.App, reqPath string) (string, int, bool) {
	// Exact match first.
	if rec, err := app.FindFirstRecordByFilter("site_redirects", "enabled = true && source_path = {:p}", dbx.Params{"p": reqPath}); err == nil {
		code := rec.GetInt("status_code")
		if code != http.StatusFound {
			code = http.StatusMovedPermanently
		}
		return rec.GetString("destination"), code, true
	}
	// Wildcard prefix rules (e.g., /old/* -> /new/* or /new).
	recs, err := app.FindRecordsByFilter("site_redirects", "enabled = true && source_path ~ '*'", "source_path", 100, 0)
	if err != nil {
		return "", 0, false
	}
	for _, rec := range recs {
		src := rec.GetString("source_path")
		if !strings.HasSuffix(src, "/*") {
			continue
		}
		prefix := strings.TrimSuffix(src, "*")
		if strings.HasPrefix(reqPath, prefix) {
			rest := strings.TrimPrefix(reqPath, prefix)
			dest := rec.GetString("destination")
			if strings.HasSuffix(dest, "/*") {
				dest = strings.TrimSuffix(dest, "*") + rest
			}
			code := rec.GetInt("status_code")
			if code != http.StatusFound {
				code = http.StatusMovedPermanently
			}
			return dest, code, true
		}
	}
	return "", 0, false
}

func injectAnalyticsScript(htmlBytes []byte) []byte {
	// Avoid double injection if author manually included /_s/m.js.
	if bytes.Contains(htmlBytes, []byte("/_s/m.js")) {
		return htmlBytes
	}
	tag := []byte(`<script defer data-cfasync="false" src="/_s/m.js?v=` + analyticsScriptVersion + `"></script>`)
	lower := bytes.ToLower(htmlBytes)
	if idx := bytes.LastIndex(lower, []byte("</head>")); idx >= 0 {
		out := make([]byte, 0, len(htmlBytes)+len(tag))
		out = append(out, htmlBytes[:idx]...)
		out = append(out, tag...)
		out = append(out, htmlBytes[idx:]...)
		return out
	}
	if idx := bytes.LastIndex(lower, []byte("</body>")); idx >= 0 {
		out := make([]byte, 0, len(htmlBytes)+len(tag))
		out = append(out, htmlBytes[:idx]...)
		out = append(out, tag...)
		out = append(out, htmlBytes[idx:]...)
		return out
	}
	return htmlBytes
}
