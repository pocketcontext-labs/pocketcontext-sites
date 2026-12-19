package sitesruntime

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	_ "github.com/mattn/go-sqlite3"
	"github.com/pocketcontext-labs/pocketcontext-core/appserver"
	"github.com/pocketcontext-labs/pocketcontext-core/portablebackup"
	"github.com/pocketcontext-labs/pocketcontext-core/sqliteuri"
	"github.com/pocketcontext-labs/pocketcontext-sites/internal/buildinfo"
)

func registerPortableBackupRoute(e *core.ServeEvent) {
	e.Router.GET("/api/sites/portable-backup", func(re *core.RequestEvent) error {
		re.Response.Header().Set("Cache-Control", "no-store")
		project, _ := re.App.Store().Get(portableBackupProjectStore).(*appserver.Project)
		if project == nil {
			return re.InternalServerError("Project context unavailable.", nil)
		}
		// Flush analytics buffer so the backup captures recent events.
		if eng := getAnalyticsEngine(re.App); eng != nil {
			_ = eng.FlushNow(re.Request.Context())
		}
		tmpDir, err := os.MkdirTemp("", "sites-portable-backup-*")
		if err != nil {
			return re.InternalServerError("Could not create temporary backup directory.", err)
		}
		defer os.RemoveAll(tmpDir)

		outZip := filepath.Join(tmpDir, "sites-backup.zip")
		if err := CreatePortableBackup(re.Request.Context(), project, outZip); err != nil {
			return re.InternalServerError("Could not build portable backup.", err)
		}
		f, err := os.Open(outZip)
		if err != nil {
			return re.InternalServerError("Could not open backup archive.", err)
		}
		defer f.Close()
		info, _ := f.Stat()
		filename := fmt.Sprintf("pocketcontext-sites-backup-%s.zip", time.Now().UTC().Format("20060102-150405"))
		re.Response.Header().Set("Content-Type", "application/zip")
		re.Response.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
		if info != nil {
			re.Response.Header().Set("Content-Length", fmt.Sprintf("%d", info.Size()))
		}
		re.Response.WriteHeader(http.StatusOK)
		_, err = io.Copy(re.Response, f)
		return err
	}).Bind(apis.RequireAuth("users"))
}

// CreatePortableBackup writes a portable drop-backup/v1 ZIP for local CLI & Studio download.
func CreatePortableBackup(ctx context.Context, project *appserver.Project, outZip string) error {
	projectDir := filepath.Dir(project.DB)
	liveDB := filepath.Join(project.Cache, "live", "data.db")
	if _, err := os.Stat(liveDB); err != nil {
		liveDB = project.DB
	}
	tmpDir, err := os.MkdirTemp("", "sites-backup-stage-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	return portablebackup.Create(ctx, outZip, portablebackup.CreateOptions{
		App:                "sites",
		Version:            buildinfo.Version,
		LiveDB:             liveDB,
		LocalDir:           projectDir,
		ExcludeLocal:       []string{"sites.db"},
		StoreLocalPrefixes: []string{"storage"},
		MaxBytes:           5 << 30,
		TempDir:            tmpDir,
		SanitizeDB:         sanitizePortableDB,
	})
}

func sanitizePortableDB(ctx context.Context, dbPath string) error {
	_ = portablebackup.ScrubPocketBaseAuthSnapshot(ctx, dbPath)
	u := sqliteuri.File(dbPath)
	db, err := sql.Open("sqlite3", u.String())
	if err != nil {
		return err
	}
	defer db.Close()
	for _, stmt := range []string{
		"PRAGMA trusted_schema = OFF",
		"UPDATE site_forms SET notify_webhook_url = '', notify_webhook_secret = '', webhook_last_status = 0, webhook_last_error = '', webhook_last_delivery_at = ''",
		"UPDATE sites_settings SET resend_api_key = ''",
		"UPDATE sites_settings SET form_challenge_secret = ''",
		"DELETE FROM analytics_salts",
		"DELETE FROM site_upload_links",
		"DELETE FROM sites_idempotency",
		"VACUUM",
	} {
		_, _ = db.ExecContext(ctx, stmt)
	}
	return nil
}

// ReconcileRestoredOwner updates the single restored users record to the destination owner email.
func ReconcileRestoredOwner(ctx context.Context, dbPath, ownerEmail string, localMode bool) error {
	u := sqliteuri.File(dbPath)
	db, err := sql.Open("sqlite3", u.String())
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.ExecContext(ctx, "UPDATE users SET email = ? WHERE id IN (SELECT id FROM users LIMIT 1)", ownerEmail)
	if err != nil {
		return err
	}
	if localMode {
		_, _ = db.ExecContext(ctx, "DELETE FROM _sites_drop_identity")
	}
	return nil
}
