package appconfig

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"

	"github.com/pocketcontext-labs/pocketcontext-core/appserver"

	assets "github.com/pocketcontext-labs/pocketcontext-sites"
)

// PublicPasswordField is the hidden flag on the account that records whether its
// password met the public mode rule when it was saved.
const PublicPasswordField = "publicPasswordStrong"

const (
	minPublicPasswordLength   = 12
	minPublicPasswordDistinct = 5
)

func publicPasswordStrong(password string) bool {
	if utf8.RuneCountInString(password) < minPublicPasswordLength {
		return false
	}
	distinct := map[rune]bool{}
	for _, r := range password {
		distinct[r] = true
	}
	return len(distinct) >= minPublicPasswordDistinct
}

// PublicConfig is the validated server.json SQL/search configuration.
type PublicConfig struct {
	Collections    []string
	Columns        map[string][]string
	Indexes        []string
	authCollection string
}

var (
	publicCollectionName    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_]*$`)
	publicFormSubmitPath    = regexp.MustCompile(`^/_s/forms/[a-z0-9]+(?:-[a-z0-9]+)*$`)
	publicFormChallengePath = regexp.MustCompile(`^/_s/forms/[a-z0-9]+(?:-[a-z0-9]+)*/challenge$`)
	uploadLinkPath          = regexp.MustCompile(`^/api/sites/upload/[A-Za-z0-9_-]{32}$`)
	ownerMediaPath       = regexp.MustCompile(`^/api/sites/media/[A-Za-z0-9_-]{1,64}$`)
	ownerBlobPath        = regexp.MustCompile(`^/api/sites/blob/[0-9a-f]{64}$`)
)

func isReservedSystemPrefix(p string) bool {
	if p == "/api" || strings.HasPrefix(p, "/api/") ||
		p == "/oauth" || strings.HasPrefix(p, "/oauth/") ||
		p == "/bundle" || strings.HasPrefix(p, "/bundle/") ||
		p == "/_" || strings.HasPrefix(p, "/_/") ||
		p == "/.well-known" || strings.HasPrefix(p, "/.well-known/") ||
		p == "/mcp" || strings.HasPrefix(p, "/mcp/") {
		return true
	}
	return false
}

// LoadPublicConfig reads the embedded server.json.
func LoadPublicConfig() (*PublicConfig, error) {
	data, err := fs.ReadFile(assets.Assets, "server.json")
	if err != nil {
		return nil, err
	}
	return ParsePublicConfig(data)
}

// ParsePublicConfig validates the public section of a server.json document.
func ParsePublicConfig(data []byte) (*PublicConfig, error) {
	var raw struct {
		AuthCollection string              `json:"authCollection"`
		Tables         map[string][]string `json:"tables"`
		Public         *struct {
			Collections []string `json:"collections"`
		} `json:"public"`
		Search *struct {
			Indexes map[string]json.RawMessage `json:"indexes"`
		} `json:"search"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("server.json is invalid: %w", err)
	}
	if raw.Public == nil || len(raw.Public.Collections) == 0 {
		return nil, errors.New(`server.json has no "public" section listing collections`)
	}
	if raw.AuthCollection == "" {
		return nil, errors.New("server.json has no authCollection")
	}
	cfg := &PublicConfig{Columns: map[string][]string{}, authCollection: raw.AuthCollection}
	for _, name := range raw.Public.Collections {
		switch {
		case !publicCollectionName.MatchString(name):
			return nil, fmt.Errorf("public collection %q is a system collection or an invalid name", name)
		case strings.EqualFold(name, raw.AuthCollection):
			return nil, fmt.Errorf("public collection %q is the auth collection", name)
		case raw.Tables[name] == nil:
			return nil, fmt.Errorf("public collection %q is not in tables", name)
		case cfg.Columns[name] != nil:
			return nil, fmt.Errorf("public collection %q is listed twice", name)
		}
		cfg.Collections = append(cfg.Collections, name)
		cfg.Columns[name] = raw.Tables[name]
	}
	for name := range raw.Tables {
		if cfg.Columns[name] == nil {
			return nil, fmt.Errorf("table %q is readable through SQL but is not in public.collections; list it or remove it from tables", name)
		}
	}
	if raw.Search != nil {
		for name := range raw.Search.Indexes {
			cfg.Indexes = append(cfg.Indexes, name)
		}
		slices.Sort(cfg.Indexes)
	}
	return cfg, nil
}

// Listed reports whether a collection is on the public allowlist.
func (c *PublicConfig) Listed(name string) bool { return c.Columns[name] != nil }

// Route is the strict deny-by-default public route allowlist for PocketContext Sites.
// Generic PocketBase REST collection routes stay off the allowlist.
// Host-level isolation between DROP_CUSTOM_DOMAIN (public static site + /_s/*) and
// DROP_DOMAIN (Studio UI + owner/agent APIs + MCP) is enforced by sitesruntime.
func (c *PublicConfig) Route(method, path string) bool {
	if path == "/api/drop/sign-in" {
		return method == http.MethodGet || method == http.MethodPost
	}
	if method == http.MethodPut {
		return uploadLinkPath.MatchString(path)
	}
	read := method == http.MethodGet || method == http.MethodHead
	if read {
		switch path {
		case "/", "/bundle/login", "/bundle/login.js", "/api/bundle/auth-mode",
			"/api/context/schema", "/api/realtime", "/api/sites/portable-backup",
			"/api/sites/wake-status", "/api/sites/wake-webhook", "/.well-known/drop/wake",
			"/_s/m.js":
			return true
		}
		if ownerMediaPath.MatchString(path) || ownerBlobPath.MatchString(path) || publicFormChallengePath.MatchString(path) {
			return true
		}
		if strings.HasPrefix(path, "/assets/") && appserver.ReaderAssetName(strings.TrimPrefix(path, "/assets/")) {
			return true
		}
		// Static site paths served strictly when Host == DROP_CUSTOM_DOMAIN
		// (denied/404 on DROP_DOMAIN by sitesruntime).
		if strings.HasPrefix(path, "/") && !isReservedSystemPrefix(path) && !strings.HasPrefix(path, "/_s/") && path != "/_s" {
			return true
		}
	}
	if method == http.MethodPost {
		switch path {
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
			"/api/sites/wake-webhook-test",
			"/_s/e":
			return true
		}
		if publicFormSubmitPath.MatchString(path) {
			return true
		}
	}
	return false
}

// PublicRoute is the public route allowlist of Policy, built from server.json.
func PublicRoute(core.App) func(method, path string) bool {
	return publicRoute(LoadPublicConfig())
}

func publicRoute(cfg *PublicConfig, err error) func(method, path string) bool {
	if err != nil || cfg == nil {
		return func(string, string) bool { return false }
	}
	return cfg.Route
}

func checkPublicReady(app core.App, cfg *PublicConfig) error {
	for _, name := range cfg.Collections {
		collection, err := app.FindCollectionByNameOrId(name)
		if err != nil {
			return fmt.Errorf("public collection %q does not exist", name)
		}
		if collection.System || collection.Type != core.CollectionTypeBase {
			return fmt.Errorf("public collection %q must be an ordinary base collection", name)
		}
	}
	accounts, err := app.FindRecordsByFilter(cfg.authCollection, "", "", 2, 0)
	if err != nil {
		return err
	}
	if len(accounts) != 1 {
		return fmt.Errorf("public mode needs the project's account; run `%s init` first", Identity.Command)
	}
	if !accounts[0].GetBool(PublicPasswordField) {
		return fmt.Errorf("public mode needs a stronger account password (at least %d characters, %d of them different); run `%s password`, then start again",
			minPublicPasswordLength, minPublicPasswordDistinct, Identity.Command)
	}
	return nil
}

var publicServing atomic.Bool

// MarkPublicServing makes this process refuse weak account passwords.
func MarkPublicServing() { publicServing.Store(true) }

func bindPublicGuards(app core.App) {
	password := func(e *core.RecordEvent) error {
		if plain := e.Record.GetString("password"); plain != "" {
			strong := publicPasswordStrong(plain)
			if !strong && publicServing.Load() {
				return router.NewBadRequestError(fmt.Sprintf("Public mode needs a password of at least %d characters, %d of them different.", minPublicPasswordLength, minPublicPasswordDistinct), nil)
			}
			e.Record.Set(PublicPasswordField, strong)
		}
		return e.Next()
	}
	app.OnRecordCreate("users").BindFunc(password)
	app.OnRecordUpdate("users").BindFunc(password)
	app.OnRealtimeSubscribeRequest().BindFunc(func(e *core.RealtimeSubscribeRequestEvent) error {
		if appserver.IsPublicRequest(e.Request) {
			cfg, err := LoadPublicConfig()
			for _, subscription := range e.Subscriptions {
				if err != nil || !cfg.Listed(subscriptionCollection(subscription)) {
					return e.ForbiddenError("This subscription is not available on the public origin.", nil)
				}
			}
		}
		return e.Next()
	})
}

func subscriptionCollection(subscription string) string {
	name, _, _ := strings.Cut(subscription, "?")
	name, _, _ = strings.Cut(name, "/")
	return name
}

// ValidatedMCPPublicRequest reports whether r already passed pocketcontext-core's
// public Host/Origin boundary for MCP requests.
func ValidatedMCPPublicRequest(r *http.Request) bool {
	if !appserver.IsPublicRequest(r) {
		return false
	}
	origin, ok := appserver.PublicOrigin(r)
	if !ok || origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	return err == nil && u.Scheme == "https" && u.Host != "" && strings.EqualFold(u.Host, r.Host)
}
