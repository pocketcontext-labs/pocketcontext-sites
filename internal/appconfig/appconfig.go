// Package appconfig holds everything that makes this server PocketContext Sites
// rather than another application of pocketcontext-core: identity, public route
// allowlist, maintenance reads, copy and hooks.
package appconfig

import (
	"fmt"
	"html"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/pocketcontext-labs/pocketcontext-core/appidentity"
	"github.com/pocketcontext-labs/pocketcontext-core/appserver"
	"github.com/pocketcontext-labs/pocketcontext-core/maintenance"
	"github.com/pocketcontext-labs/pocketcontext-core/mcpobserve"
	"github.com/pocketcontext-labs/pocketcontext-core/profiles"

	assets "github.com/pocketcontext-labs/pocketcontext-sites"
	"github.com/pocketcontext-labs/pocketcontext-sites/internal/buildinfo"
	"github.com/pocketcontext-labs/pocketcontext-sites/internal/pocketcontext/server"
	"github.com/pocketcontext-labs/pocketcontext-sites/internal/sitesruntime"
)

// Identity names PocketContext Sites everywhere.
var Identity = appidentity.Identity{
	AppID:             "pocketcontext-sites",
	DisplayName:       "Sites",
	Command:           "pocketcontext-sites",
	SkillName:         "pocketcontext-sites",
	Marker:            ".pocketcontext-sites",
	RouterMarker:      ".pocketcontext-sites-router",
	RegistryNamespace: "pocketcontext-sites",
	CacheRoot:         "pocketcontext-sites",
	SocketHost:        "pocketcontext-sites.internal",
	SocketDirPrefix:   "pocketcontext-sites",
	DefaultPort:       8106,
	DatabaseFile:      "sites.db",
	ConfigFile:        "pocketcontext-sites.json",
	EnvPrefix:         "POCKETCONTEXT_SITES",
	LocalKeyHeader:    "X-PocketContext-Sites-Local-Key",
	LocalAccountEmail: "account@local.invalid",
	ReaderStorageKey:  "pocketcontext.sites.reader.auth",
}

func signInCodeEmail(m appserver.OTPCodeEmail) (subject, body, plain string) {
	code := html.EscapeString(m.Code)
	domain := html.EscapeString(m.Domain)
	link := html.EscapeString(m.Link)
	subject = m.Code + " is your PocketContext Sites sign-in code"
	body = `<!doctype html><html><body style="margin:0;padding:0;background:#ffffff">` +
		`<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="background:#ffffff"><tr><td align="center" style="padding:48px 24px">` +
		`<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="max-width:440px;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Helvetica,Arial,sans-serif;color:#111827">` +
		`<tr><td align="center" style="font-size:44px;line-height:52px;font-weight:700;letter-spacing:4px;color:#111827">` + code + `</td></tr>` +
		`<tr><td align="center" style="padding-top:8px;font-size:18px;line-height:26px;color:#111827">is your PocketContext Sites sign-in code.</td></tr>` +
		`<tr><td align="center" style="padding-top:16px;font-size:15px;line-height:22px;color:#374151">The code expires in 15 minutes.</td></tr>` +
		`<tr><td align="center" style="padding-top:24px;font-size:13px;line-height:20px;color:#6b7280">Never share this code or enter it anywhere other than <a href="https://` + domain + `">` + domain + `</a>.</td></tr>` +
		`<tr><td align="center" style="padding-top:16px;font-size:13px;line-height:20px;color:#6b7280">Or open this link: <a href="` + link + `">Log in to PocketContext Sites</a></td></tr>` +
		`</table></td></tr></table></body></html>`
	plain = m.Code + "\n\nEnter this code on https://" + m.Domain + " to sign in to PocketContext Sites. It expires in 15 minutes.\n\nOr open: " + m.Link + "\n"
	return subject, body, plain
}

// Text is the copy shown to people.
var Text = appserver.Text{
	AccountName:        "PocketContext Sites",
	LegacyRecreateHint: "Use the release that created it, or start a new project with `pocketcontext-sites init --db NEW_PATH`",
	OAuthResourceName:  "PocketContext Sites",
	OAuthConsent: appserver.OAuthConsentText{
		ConnectionsHTML: `<p>These apps can read, search, query, publish, edit, and roll back static site releases, manage media and redirects, read contact form messages, and inspect site analytics through MCP tools. Revoke access to disconnect an app.</p>`,
		RequestHTML:     `<p><strong>{{.Name}}</strong> is asking to read, search, query, publish, edit, and roll back static site releases, read contact submissions, and inspect analytics in this workspace.</p><p>This does not grant server administration, shell, or arbitrary host file access.</p>`,
		SignInHTML:      `If you are not signed in, open your fresh {{.Product}} sign-in link in another tab of this browser, then return here. You can also <a href="/" target="_blank" rel="noopener">open PocketContext Sites</a> and sign in.`,
		Page: appserver.OAuthPage{
			CSS:             oauthPageCSS,
			BrandHTML:       oauthBrandHTML,
			SignInPath:      "/#/signin",
			ConnectionsPath: "/#/connect",
		},
	},
	BudgetExhausted: "Request budget exhausted. Retry after the indicated delay.",
	OTPSubject:      "Log in to PocketContext Sites",
	OTPSenderName:   "PocketContext Sites",
	OTPLoginPath:    "/#/login",
	OTPCodeEmail:    signInCodeEmail,
}

const oauthBrandHTML = `<div class="sites-brand"><svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32" width="32" height="32" aria-hidden="true"><rect x="2" y="2" width="28" height="28" rx="8" fill="#182026"/><rect x="6" y="7" width="20" height="4" rx="1.5" fill="#c8f169"/><rect x="6" y="13.5" width="12" height="11.5" rx="2" fill="#ffffff"/><rect x="20" y="13.5" width="6" height="11.5" rx="2" fill="#ffffff" opacity="0.65"/></svg><div><span>PocketContext</span><strong>Sites</strong></div></div>`

const oauthPageCSS = `:root{color-scheme:light}
*{box-sizing:border-box}
[hidden]{display:none!important}
html{background:#f8f9fa}
body{margin:0 auto;min-height:100dvh;max-width:420px;padding:36px 24px;display:flex;flex-direction:column;justify-content:center;background:radial-gradient(ellipse at 50% 20%,#275d450d,transparent 65%);color:#43505b;font:16px/1.6 Inter,ui-sans-serif,-apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;overflow-wrap:anywhere}
.sites-brand{display:inline-flex;align-items:center;gap:10px;margin-bottom:28px}
.sites-brand svg{display:block;flex-shrink:0}
.sites-brand span{display:block;color:#182026;font:600 16px/1.2 Inter,ui-sans-serif,sans-serif;letter-spacing:-.2px}
.sites-brand strong{display:block;margin-top:2px;color:#275d45;font:600 12px/1.1 Inter,ui-sans-serif,sans-serif;letter-spacing:.16em;text-transform:uppercase}
h1{margin:0 0 18px;color:#182026;font:600 28px/1.2 Inter,ui-sans-serif,sans-serif;letter-spacing:-.5px}
p{margin:0 0 14px}
p strong{color:#182026;font-weight:600}
small{display:block;margin:0 0 24px;color:#5c6b77;font-size:16px}
button,a{font:inherit;-webkit-tap-highlight-color:transparent;touch-action:manipulation}
button{cursor:pointer}
button:disabled{opacity:.6;cursor:wait}
a{color:#275d45}
#approve,#signin{display:block;width:100%;padding:12px 18px;border:0;border-radius:8px;background:#275d45;color:#ffffff;font-weight:550;text-align:center;text-decoration:none}
#approve:hover,#signin:hover{background:#1f4c38}
#deny{display:block;margin:8px auto 0;padding:10px 12px;border:0;background:none;color:#5c6b77;text-decoration:underline}
#message{margin:14px 0;color:#b42318;white-space:pre-wrap}
#message:empty{display:none}
#signin+p,#message+p{margin-top:24px;text-align:center}
button:focus-visible,a:focus-visible{outline:2px solid #275d45;outline-offset:3px}`

// Observe lists the diagnostic labels of the MCP tools and the routes they call.
var Observe = mcpobserve.Policy{
	Tools:     strings.Fields("sites_read sites_search sites_schema sites_query sites_write"),
	APIRoutes: strings.Fields("/api/context/schema /api/context/query /api/context/search /api/sites/read /api/sites/agent-write"),
}

// Policy returns the public routes, maintenance reads, budgets, and observability lists.
func Policy() appserver.Policy {
	return appserver.Policy{
		Accounts:         appserver.AccountsSingle,
		AllowPublicUIDev: true,
		PublicRoute:      PublicRoute,
		Maintenance: maintenance.Policy{
			ReadPosts: map[string]bool{
				"/api/context/query":  true,
				"/api/context/search": true,
				"/api/sites/read":     true,
			},
			ReadGets: map[string]bool{
				"/api/context/schema": true,
			},
		},
		Observe:         Observe,
		OAuthScope:      "sites",
		PublicBodyLimit: 100 << 20,
		Hosted: appserver.HostedBudget{
			Label:     "sites",
			Burst:     1200,
			PerSecond: 100,
		},
		Legacy: appserver.LegacySchema{
			Migrations:  []string{},
			Tables:      []string{},
			Description: "unsupported",
		},
	}
}

// Hooks returns the product code at each point the server diverges.
func Hooks() appserver.Hooks {
	return appserver.Hooks{
		PreRegister: func(app core.App, _ *appserver.Project, opts appserver.ServeOptions) error {
			if opts.HTTPSDomain == "" {
				return nil
			}
			cfg, err := LoadPublicConfig()
			if err != nil {
				return fmt.Errorf("public mode refused: %w", err)
			}
			if opts.Hosted {
				return nil
			}
			app.OnServe().BindFunc(func(e *core.ServeEvent) error {
				if err := checkPublicReady(e.App, cfg); err != nil {
					return fmt.Errorf("public mode refused: %w", err)
				}
				return e.Next()
			})
			return nil
		},
		Register: func(app core.App, ctx appserver.RegisterContext) error {
			data, err := assets.Assets.ReadFile("server.json")
			if err != nil {
				return err
			}
			server.RegisterDatabaseBytes(app, data, ctx.LivePath)
			bindPublicGuards(app)
			return sitesruntime.Register(app, ctx)
		},
		MCPRedirectExceptions: sitesruntime.MCPRedirectExceptions,
	}
}

// Runtime is the one validated runtime of this process.
var Runtime = mustRuntime()

// Profiles is this application's private profile registry.
var Profiles *profiles.Store = Runtime.Profiles()

func mustRuntime() *appserver.Runtime {
	rt, err := NewRuntime(Hooks(), Policy())
	if err != nil {
		panic(err)
	}
	return rt
}

// NewRuntime builds a validated pocketcontext-core runtime with custom hooks and policy.
func NewRuntime(hooks appserver.Hooks, policy appserver.Policy) (*appserver.Runtime, error) {
	return appserver.New(appserver.Config{
		Identity: Identity, Version: buildinfo.Version, Commit: buildinfo.Commit, Assets: assets.Assets,
		Policy: policy, Hooks: hooks, Text: Text,
	})
}
