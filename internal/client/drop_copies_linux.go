//go:build linux && sites_drop

package client

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/pocketcontext-labs/pocketcontext-sites/internal/appconfig"
	"github.com/pocketcontext-labs/pocketcontext-sites/internal/dropfiles"
	"github.com/pocketcontext-labs/pocketcontext-sites/internal/sitesruntime"
	"github.com/pocketcontext-labs/pocketcontext-sites/internal/workspacecopy"
	"github.com/pocketcontext-labs/pocketcontext-core/appserver"
)

func dropPolicy() appserver.Policy {
	policy := appconfig.Policy()
	base := policy.PublicRoute
	policy.PublicRoute = func(app core.App) func(string, string) bool {
		allowed := base(app)
		return func(method, path string) bool {
			switch path {
			case "/api/workspace/copies":
				return method == http.MethodGet || method == http.MethodPost
			case "/api/workspace/copies/restore":
				return method == http.MethodPost
			default:
				return allowed(method, path)
			}
		}
	}
	return policy
}

func registerWorkspaceCopies(e *core.ServeEvent, p *appserver.Project, id string) error {
	objects, err := dropfiles.FromEnvironment()
	if err != nil {
		return err
	}
	return workspacecopy.Register(e, workspacecopy.Config{Root: filepath.Dir(p.Cache), AppID: id, IdentityTable: "_sites_drop_identity", Files: copyOriginals, Objects: objects, Confirm: confirmCopy})
}

func copyOriginals(ctx context.Context, db *sql.DB) ([]workspacecopy.File, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT DISTINCT b.sha256, b.size_bytes
		FROM site_blobs b
		WHERE b.sha256 IN (
			SELECT f.sha256 FROM site_files f
			JOIN sites_settings s ON s.active_release_id = f.release_id
			WHERE s.singleton = 'default'
			UNION
			SELECT m.sha256 FROM site_media m WHERE m.archived_at = ''
		)
		ORDER BY b.sha256
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var files []workspacecopy.File
	for rows.Next() {
		var f workspacecopy.File
		if err := rows.Scan(&f.SHA256, &f.Size); err != nil {
			return nil, err
		}
		if len(f.SHA256) != 64 || f.Size < 0 || f.Size > sitesruntime.MaxSingleFileBytes {
			return nil, errors.New("invalid site blob metadata in snapshot")
		}
		f.Path = "sites-blobs/" + f.SHA256[:2] + "/" + f.SHA256
		files = append(files, f)
	}
	return files, rows.Err()
}

func confirmCopy(ctx context.Context) error {
	port := os.Getenv("NIBRUN_HOOK_PORT")
	if port == "" {
		port = "8081"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1:"+port+"/control/sync", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+os.Getenv("NIBRUN_HOOK_TOKEN"))
	client := http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("replica sync returned HTTP %d", resp.StatusCode)
	}
	return nil
}
