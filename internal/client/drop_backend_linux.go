//go:build linux && sites_drop

package client

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/pocketcontext-labs/pocketcontext-core/appserver"
	"github.com/pocketcontext-labs/pocketcontext-core/sqliteuri"
	"github.com/pocketcontext-labs/pocketcontext-sites/internal/appconfig"
)

var dropAppID = regexp.MustCompile(`^d-[a-z0-9]{15}$`)

// ServeDropBackend runs the loopback hosted Forms server managed by dropsupervisor.
func ServeDropBackend(ctx context.Context, mode string) error {
	return serveDropBackend(ctx, mode, func(code string) error { return sendDropSignInCode(ctx, code) })
}

func serveDropBackend(ctx context.Context, mode string, submitCode func(string) error) error {
	if mode != "local" && mode != "new" && mode != "recovered" {
		return errors.New("invalid Drop backend boot mode")
	}
	appID := os.Getenv("DROP_APP_ID")
	if appID == "" {
		appID = os.Getenv("CREW_DROP_APP_ID")
	}
	if !dropAppID.MatchString(appID) {
		return errors.New("invalid DROP_APP_ID")
	}
	root := os.Getenv("NIBRUN_DATA_DIR")
	if root == "" {
		root = "/app/data"
	}
	if !filepath.IsAbs(root) {
		return errors.New("NIBRUN_DATA_DIR must be absolute")
	}
	addr := os.Getenv("CREW_DROP_BACKEND_ADDR")
	if addr == "" {
		addr = "127.0.0.1:18080"
	}
	ap, err := netip.ParseAddrPort(addr)
	if err != nil || !ap.Addr().IsLoopback() || ap.Port() == 0 {
		return errors.New("CREW_DROP_BACKEND_ADDR must be a loopback IP and port")
	}

	hooks := appconfig.Hooks()
	onStart := hooks.OnServeStart
	hooks.OnServeStart = func(e *core.ServeEvent, p *appserver.Project) error {
		if err := bindDropDatabase(e.App, appID, mode == "new"); err != nil {
			return err
		}
		if err := attachDropAssets(ctx, e.App, p, appID); err != nil {
			return err
		}
		if err := registerWorkspaceCopies(e, p, appID); err != nil {
			return err
		}
		if onStart != nil {
			return onStart(e, p)
		}
		return nil
	}
	rt, err := appconfig.NewRuntime(hooks, dropPolicy())
	if err != nil {
		return err
	}
	projectDir := filepath.Join(root, "sites", "project")
	if err := os.MkdirAll(projectDir, 0700); err != nil {
		return err
	}
	if err := os.Setenv("XDG_CACHE_HOME", filepath.Join(root, "sites", "private")); err != nil {
		return err
	}
	p, err := rt.Resolve(filepath.Join(projectDir, "sites.db"))
	if err != nil {
		return err
	}
	p.Cache = filepath.Join(root, "sites", "private")
	if p.Config.Instance != "" && p.Config.Instance != appID {
		return errors.New("Drop volume belongs to another application")
	}
	p.Config.Instance = appID
	if err := os.MkdirAll(p.Cache, 0700); err != nil {
		return err
	}
	unlock, err := lockDropVolume(p.Cache)
	if err != nil {
		return err
	}
	defer unlock()
	init, err := prepareDropBoot(p, appID, mode)
	if err != nil {
		return err
	}
	proxy := &appserver.HostedProxy{
		Header:   appserver.HostedProxyXForwardedFor,
		Networks: []netip.Prefix{netip.PrefixFrom(ap.Addr(), ap.Addr().BitLen())},
	}
	domain := os.Getenv("DROP_DOMAIN")
	if domain == "" {
		domain = os.Getenv("POCKETCONTEXT_DOMAIN")
	}
	var additionalDomains []string
	if custom := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(os.Getenv("DROP_CUSTOM_DOMAIN")), ".")); custom != "" && custom != domain {
		additionalDomains = append(additionalDomains, custom)
	}
	identityRaw := os.Getenv("DROP_IDENTITY_LOGIN")
	if identityRaw == "" {
		identityRaw = os.Getenv("POCKETCONTEXT_IDENTITY_LOGIN")
	}
	identityLogin, err := appserver.ParseHostedIdentityLogin(
		identityRaw, strings.TrimPrefix(appID, "d-"), "https://"+domain+"/",
	)
	if err != nil {
		return err
	}
	if identityLogin != nil {
		for _, extra := range additionalDomains {
			identityLogin.AdditionalRedirectURLs = append(identityLogin.AdditionalRedirectURLs, "https://"+extra+"/")
		}
	}
	return appserver.ServeContext(ctx, p, appserver.ServeOptions{
		Hosted: true, Headless: true, MCP: true, MCPHandler: newMCPHandler,
		HTTPSDomain: domain, AdditionalDomains: additionalDomains, HostedHTTPAddress: addr, HostedProxy: proxy,
		HostedConfig: &appserver.HostedConfig{
			IdentityLogin:     identityLogin,
			IdentityLoginPath: "/api/drop/sign-in",
			OwnerEmail:        os.Getenv("DROP_OWNER_EMAIL"),
			SendSignInCode:    submitCode,
		},
		HostedInit: init, HostedRestore: mode == "recovered",
	})
}

func bindDropDatabase(app core.App, appID string, initialize bool) error {
	return app.RunInTransaction(func(tx core.App) error {
		if initialize {
			if _, err := tx.DB().NewQuery("CREATE TABLE IF NOT EXISTS _sites_drop_identity (app_id TEXT PRIMARY KEY NOT NULL)").Execute(); err != nil {
				return err
			}
			if _, err := tx.DB().NewQuery("INSERT INTO _sites_drop_identity (app_id) SELECT {:id} WHERE NOT EXISTS (SELECT 1 FROM _sites_drop_identity)").Bind(dbx.Params{"id": appID}).Execute(); err != nil {
				return err
			}
		}
		var ids []string
		if err := tx.DB().NewQuery("SELECT app_id FROM _sites_drop_identity").Column(&ids); err != nil {
			return fmt.Errorf("read Drop database identity: %w", err)
		}
		if len(ids) != 1 || ids[0] != appID {
			return errors.New("unexpected Drop database identity")
		}
		return nil
	})
}

func prepareDropBoot(p *appserver.Project, appID, mode string) (bool, error) {
	store := appserver.NewStore(p)
	live, err := regularDropFile(store.LivePath())
	if err != nil {
		return false, err
	}
	snapshot, err := regularDropFile(p.DB)
	if err != nil {
		return false, err
	}
	if !live {
		if mode == "local" || (mode == "new" && snapshot) || (mode == "recovered" && !snapshot) {
			return false, errors.New("unexpected Drop project layout for boot mode")
		}
		return mode == "new", nil
	}

	u := sqliteuri.File(store.LivePath())
	u.RawQuery = "mode=ro&_busy_timeout=5000"
	db, err := sql.Open("sqlite3", u.String())
	if err != nil {
		return false, err
	}
	defer db.Close()
	var identities, users int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name='_sites_drop_identity'").Scan(&identities); err != nil {
		return false, err
	}
	if identities > 0 {
		var count, matching int
		if err := db.QueryRow("SELECT count(*),count(CASE WHEN app_id=? THEN 1 END) FROM _sites_drop_identity", appID).Scan(&count, &matching); err != nil {
			return false, err
		}
		if count != 1 || matching != 1 {
			return false, errors.New("local SQLite identity differs from Drop placement")
		}
	} else if mode != "new" {
		return false, errors.New("local SQLite database is missing its Drop identity")
	}
	if mode == "new" {
		if err := db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name='users'").Scan(&users); err != nil {
			return false, err
		}
		if users > 0 {
			if err := db.QueryRow("SELECT count(*) FROM users").Scan(&users); err != nil {
				return false, err
			}
		}
	}
	if err := db.Close(); err != nil {
		return false, err
	}
	if mode == "new" && users == 0 {
		if snapshot {
			if err := os.Rename(p.DB, p.DB+".interrupted-init"); err != nil {
				return false, err
			}
			store.Changed()
		}
		return true, nil
	}
	if !snapshot {
		store.Changed()
		if err := store.Close(); err != nil {
			return false, fmt.Errorf("materialize private working copy: %w", err)
		}
	}
	if snapshot {
		matches, err := p.MatchesSnapshotState()
		if err != nil {
			return false, err
		}
		if !matches {
			store.Changed()
			if err := store.Recover(true); err != nil {
				return false, fmt.Errorf("reconcile project snapshot with live SQLite: %w", err)
			}
		}
	}
	return false, nil
}

func regularDropFile(path string) (bool, error) {
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !st.Mode().IsRegular() {
		return false, fmt.Errorf("expected regular database file at %s", path)
	}
	return true, nil
}
