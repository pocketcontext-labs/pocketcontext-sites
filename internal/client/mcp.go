package client

// The MCP adapter exposes PocketContext Sites through authenticated custom APIs
// and read-only SQL/search: no shell, no arbitrary filesystem, no administration.
import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pocketcontext-labs/pocketcontext-core/appserver"
	"github.com/pocketcontext-labs/pocketcontext-core/mcpobserve"
	"github.com/pocketcontext-labs/pocketcontext-sites/internal/appconfig"
	"github.com/pocketcontext-labs/pocketcontext-sites/internal/buildinfo"
)

const (
	mcpInputLimit    = 8 << 20
	mcpResultLimit   = 6 << 20
	mcpAPILimit      = 8 << 20
	mcpRequestBudget = 64
	mcpByteBudget    = 32 << 20
)

const mcpInstructions = `This server exposes a single-owner PocketContext Sites workspace for static websites, content-addressed immutable releases with instant rollback, Media Library assets, first-party Rybbit-style analytics, and built-in contact/lead form endpoints (POST /_s/forms/{slug}).

IMPORTANT — Custom-domain-only public serving & 4-step workflow:
- By design (domain security and accountability), PocketContext Sites NEVER serves public static site pages or previews on the Drop app domain (*.pocketcontext.store / app_url). That origin is strictly private for the PocketContext Sites app and MCP. Never give the user app_url or drop_domain as a live site or preview URL.
- Always guide the user through this 4-step workflow:
  1. Build and preview locally first on the user's machine (e.g., local static server or Vite dev server) until they approve the site.
  2. Inspect workspace state first with sites_read(op="workspace.info") and media.list, then publish atomically with sites_write (release.publish for inline deploys <= 2 MiB, or upload_link.create + PUT + release.activate for larger ZIP builds).
  3. If workspace.info or the publish response shows public_status="awaiting_custom_domain" (no custom_domain attached yet), explain clearly that the release is saved and ready, and that a custom domain is required to make it publicly reachable (requires the user's own domain and positive Drop credits, no overdraft).
  4. If you also have the PocketContext Drop MCP connected, complete custom domain setup directly using the returned drop_app_id: check drop_read(what="credits") and drop_read(what="custom_domain", app=drop_app_id), call drop_write(op="custom_domain.set", input={"app": drop_app_id, "hostname": "<user-domain>"}), present the exact DNS records to add at the user's DNS provider, and verify with drop_write(op="custom_domain.check") until state="active". Otherwise share manage_url so they can attach the domain in Drop Console.

Tools: sites_read for workspace info (drop_app_id, custom_domain, public_status, active release, forms, unread inbox count), release manifests, text files, Media Library items, redirects, analytics summaries, form configurations, submissions, and wake webhook status (wake_webhook.get); sites_write to publish atomic multi-file releases (release.publish), patch or edit single files (file.put, file.patch), create one-time upload links for large ZIP/blob deploys (upload_link.create), activate or roll back releases (release.activate, release.rollback), manage redirects/forms/media, configure and test Resend email alerts (settings.update), form webhooks/alerts (form.update, form.test_alert), and cloud agent wake webhooks (wake_webhook.update, wake_webhook.test), and triage inbox submissions; sites_schema for SQL-readable tables; sites_query for read-only SQL SELECTs; and sites_search for full-text search across files, submissions, and media. There is no shell, arbitrary host file access, or server administration.`

type mcpRequestContextKey struct{}
type mcpCaller struct {
	ctx   context.Context
	host  string
	token string
}

func newMCPHandler(api http.Handler) http.Handler {
	cfg, err := appconfig.LoadPublicConfig()
	if err != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "MCP is unavailable", http.StatusServiceUnavailable)
		})
	}
	return newMCPHandlerWith(api, cfg)
}

func newMCPHandlerWith(api http.Handler, cfg *appconfig.PublicConfig) http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: appconfig.Identity.DisplayName, Version: buildinfo.Version}, &mcp.ServerOptions{
		Instructions: mcpInstructions, Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}},
	})
	server.AddReceivingMiddleware(observeMCPMethods)
	addMCPTools(server, api, cfg)
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{
		Stateless: true, JSONResponse: true, MaxRequestBodyBytes: mcpInputLimit, PropagateRequestCancellation: true,
		DisableLocalhostProtection: true,
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := appserver.MCPAuthToken(r.Context())
		if token == "" {
			http.Error(w, "MCP authorization required", http.StatusUnauthorized)
			return
		}
		if !appconfig.ValidatedMCPPublicRequest(r) {
			http.Error(w, "Configured public MCP origin required", http.StatusForbidden)
			return
		}
		caller := &mcpCaller{ctx: r.Context(), host: r.Host, token: token}
		handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), mcpRequestContextKey{}, caller)))
	})
}

type mcpResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
	err    error
}

func (w *mcpResponse) Header() http.Header { return w.header }
func (w *mcpResponse) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
}
func (w *mcpResponse) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if w.err != nil {
		return 0, w.err
	}
	if w.body.Len()+len(p) > mcpAPILimit {
		w.err = mcpDiagnosticError("limit_exceeded", "API result exceeds MCP limit; narrow the read")
		return 0, w.err
	}
	return w.body.Write(p)
}

type mcpTransport struct {
	api      http.Handler
	cfg      *appconfig.PublicConfig
	caller   *mcpCaller
	ctx      context.Context
	requests atomic.Int64
	bytes    atomic.Int64
}

func (t *mcpTransport) RoundTrip(req *http.Request) (response *http.Response, err error) {
	observation := mcpObservationFrom(t.ctx)
	route := mcpAPIRoute(req.Method, req.URL.Path)
	started := time.Now()
	status, size, dispatched := 0, int64(0), false
	defer func() {
		if observation != nil {
			observation.api(req.Method, route, status, size, dispatched, err)
		}
		if err != nil || status >= 400 {
			mcpobserve.Emit(t.ctx, mcpobserve.Event{Event: "mcp_api", Method: req.Method, Outcome: "error", Reason: mcpFailureReason(err, status), APIRoute: route, APIStatus: status, DurationMS: time.Since(started).Milliseconds(), ResponseBytes: size})
		}
	}()
	if route == "unknown" {
		return nil, mcpDiagnosticError("invalid_input", "API operation is not available through MCP")
	}
	if req.URL.RawQuery != "" {
		return nil, mcpDiagnosticError("invalid_input", "API query parameters are not available through MCP")
	}
	if t.requests.Add(1) > mcpRequestBudget {
		return nil, mcpDiagnosticError("limit_exceeded", "MCP operation request budget exceeded")
	}
	ctx, cancel := context.WithCancel(t.ctx)
	defer cancel()
	stopCaller := context.AfterFunc(t.caller.ctx, cancel)
	defer stopCaller()
	stopRequest := context.AfterFunc(req.Context(), cancel)
	defer stopRequest()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	inner := req.Clone(ctx)
	if inner.Body == nil {
		inner.Body = http.NoBody
	}
	inner.URL.Scheme, inner.URL.Host = "https", t.caller.host
	inner.Host = t.caller.host
	inner.RequestURI = inner.URL.RequestURI()
	inner.RemoteAddr = "192.0.2.1:0"
	inner.Header.Set("Authorization", t.caller.token)
	inner.Header.Del(appconfig.Identity.LocalKeyHeader)
	out := &mcpResponse{header: make(http.Header)}
	dispatched = true
	t.api.ServeHTTP(out, inner)
	status, size = out.status, int64(out.body.Len())
	if status == 0 {
		status = http.StatusOK
	}
	if out.err != nil {
		return nil, out.err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if t.bytes.Add(int64(out.body.Len())) > mcpByteBudget {
		return nil, mcpDiagnosticError("limit_exceeded", "MCP operation response budget exceeded; narrow the query")
	}
	return &http.Response{StatusCode: status, Status: fmt.Sprintf("%d %s", status, http.StatusText(status)), Header: out.header, Body: io.NopCloser(bytes.NewReader(out.body.Bytes())), ContentLength: int64(out.body.Len()), Request: req}, nil
}

func mcpAPIRoute(method, path string) string {
	switch {
	case method == http.MethodGet && path == "/api/context/schema":
		return path
	case method == http.MethodPost && (path == "/api/context/query" || path == "/api/context/search" || path == "/api/sites/read" || path == "/api/sites/agent-write"):
		return path
	default:
		return "unknown"
	}
}

func mcpClient(ctx context.Context, api http.Handler, cfg *appconfig.PublicConfig) (*Client, error) {
	caller, ok := ctx.Value(mcpRequestContextKey{}).(*mcpCaller)
	if !ok || caller.token == "" {
		return nil, mcpDiagnosticError("unauthorized", "MCP authorization required")
	}
	return &Client{Base: "https://" + caller.host, token: caller.token,
		http: &http.Client{Transport: &mcpTransport{api: api, cfg: cfg, caller: caller, ctx: ctx}, Timeout: 45 * time.Second, CheckRedirect: noRedirect}}, nil
}

func addMCPTool[I any](server *mcp.Server, api http.Handler, cfg *appconfig.PublicConfig, name, description string, readOnly bool, fn func(*Client, I) (any, error)) {
	closed, destructive := false, !readOnly
	mcp.AddTool(server, &mcp.Tool{Name: name, Description: description, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: readOnly, DestructiveHint: &destructive, OpenWorldHint: &closed}}, func(ctx context.Context, _ *mcp.CallToolRequest, input I) (result *mcp.CallToolResult, structured any, err error) {
		ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		observation := mcpObservationFrom(ctx)
		if observation != nil {
			observation.startedTool()
		}
		defer func() {
			if observation != nil {
				observation.toolError(err, ctx.Err())
			}
		}()
		c, err := mcpClient(ctx, api, cfg)
		if err != nil {
			return nil, nil, err
		}
		data, err := fn(c, input)
		if err != nil {
			return nil, nil, err
		}
		raw, err := json.Marshal(data)
		if err != nil {
			return nil, nil, &mcpClassifiedError{reason: "internal_error", err: err}
		}
		if len(raw) > mcpResultLimit {
			return nil, nil, mcpDiagnosticError("limit_exceeded", "result exceeds MCP limit; narrow the read")
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(raw)}}}, nil, nil
	})
}

type mcpSitesReadInput struct {
	Op    string         `json:"op" jsonschema:"workspace.info, release.list, release.get, file.get, media.list, redirects.list, analytics.summary, forms.list, submissions.list, submissions.get, events.list, or wake_webhook.get"`
	Input map[string]any `json:"input,omitempty" jsonschema:"operation parameters (e.g. release_id, version, path, period, country, referrer, form_slug, status, id, limit, offset)"`
}

type mcpSitesWriteInput struct {
	Op             string         `json:"op" jsonschema:"release.publish, release.create_draft, upload_link.create, release.activate, release.rollback, file.put, file.patch, media.update, media.archive, redirect.upsert, redirect.delete, form.create, form.update, form.test_alert, submission.update, settings.update, wake_webhook.update, or wake_webhook.test"`
	Input          map[string]any `json:"input,omitempty" jsonschema:"operation parameters (e.g. base_release_id, files, delete_paths, message, activate, path, content, encoding, media_id, sha256, target, replacement, release_id, version, kind, source_path, destination, status_code, slug, name, status, id, honeypot_field, min_submit_ms, require_challenge, blocked_domains, notify_webhook_url, notify_webhook_secret, notify_webhook_format, notify_email_to, resend_api_key, resend_from_email, enabled, url, secret, topics, clear, topic_id)"`
	IdempotencyKey string         `json:"idempotency_key,omitempty" jsonschema:"optional unique key to make retries safe"`
	ReportedAgent  string         `json:"reported_agent,omitempty" jsonschema:"optional agent name recorded in sites_events"`
}

type mcpSearchInput struct {
	Index      string `json:"index,omitempty" jsonschema:"search index: files, submissions, or media (default files)"`
	Query      string `json:"query" jsonschema:"search terms"`
	Limit      int    `json:"limit,omitempty" jsonschema:"results per page, 1-100, default 20"`
	Offset     int    `json:"offset,omitempty" jsonschema:"results to skip; needs generation from the first page"`
	Generation string `json:"generation,omitempty" jsonschema:"generation returned by the first page, when continuing"`
}

type mcpSchemaInput struct{}

type mcpQueryInput struct {
	SQL string `json:"sql" jsonschema:"one read-only SELECT over the columns listed by sites_schema"`
}

func addMCPTools(server *mcp.Server, api http.Handler, cfg *appconfig.PublicConfig) {
	addMCPTool(server, api, cfg, "sites_read", "Read workspace info, releases, files, Media Library items, redirects, Rybbit-style analytics summaries, forms, contact submissions, audit events, or wake webhook status.", true, func(c *Client, in mcpSitesReadInput) (any, error) {
		if strings.TrimSpace(in.Op) == "" {
			return nil, mcpDiagnosticError("invalid_input", "op is required")
		}
		return c.SitesRead(strings.TrimSpace(in.Op), in.Input)
	})
	addMCPTool(server, api, cfg, "sites_write", "Publish atomic static site releases, edit or patch files, create one-time upload links, roll back releases, manage redirects/forms/media, configure and test Resend/form/wake webhooks, and triage contact submissions.", false, func(c *Client, in mcpSitesWriteInput) (any, error) {
		if strings.TrimSpace(in.Op) == "" {
			return nil, mcpDiagnosticError("invalid_input", "op is required")
		}
		return c.SitesAgentWrite(strings.TrimSpace(in.Op), in.Input, in.IdempotencyKey, in.ReportedAgent)
	})
	addMCPTool(server, api, cfg, "sites_search", "Full-text search over site files, contact form submissions, or Media Library items.", true, func(c *Client, in mcpSearchInput) (any, error) {
		return mcpSearch(c, cfg, in)
	})
	addMCPTool(server, api, cfg, "sites_schema", "Show SQL-readable tables, columns, and search indexes.", true, func(c *Client, _ mcpSchemaInput) (any, error) {
		return c.Must(http.MethodGet, "/api/context/schema", nil)
	})
	addMCPTool(server, api, cfg, "sites_query", "Run one bounded read-only SQL SELECT over columns listed by sites_schema.", true, func(c *Client, in mcpQueryInput) (any, error) {
		if strings.TrimSpace(in.SQL) == "" {
			return nil, mcpDiagnosticError("invalid_input", "sql is required")
		}
		return c.Must(http.MethodPost, "/api/context/query", map[string]string{"sql": in.SQL})
	})
}

func mcpSearch(c *Client, cfg *appconfig.PublicConfig, in mcpSearchInput) (any, error) {
	index := strings.TrimSpace(in.Index)
	if index == "" {
		index = "files"
	}
	known := false
	for _, name := range cfg.Indexes {
		known = known || name == index
	}
	if !known {
		return nil, mcpDiagnosticError("invalid_input", "index must name a configured search index (files, submissions, or media)")
	}
	limit := in.Limit
	if limit == 0 {
		limit = 20
	}
	if strings.TrimSpace(in.Query) == "" || len(in.Query) > 4096 || len(strings.Fields(in.Query)) > 16 {
		return nil, mcpDiagnosticError("invalid_input", "query must be 1-16 terms and at most 4096 bytes")
	}
	if limit < 1 || limit > 100 || in.Offset < 0 || in.Offset > 10000 || (in.Offset > 0 && in.Generation == "") {
		return nil, mcpDiagnosticError("invalid_input", "limit must be 1-100, offset 0-10000, and a continuation needs generation")
	}
	body := map[string]any{"index": index, "query": in.Query, "limit": limit, "offset": in.Offset}
	if in.Generation != "" {
		body["expectedGeneration"] = in.Generation
	}
	return c.Must(http.MethodPost, "/api/context/search", body)
}
