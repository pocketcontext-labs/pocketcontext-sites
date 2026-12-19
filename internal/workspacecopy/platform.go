//go:build linux && sites_drop

// Package workspacecopy implements Drop platform backup and restore using
// the universal portable ZIP format (drop-backup/v1: manifest.json + local/ + s3/).
package workspacecopy

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/pocketcontext-labs/pocketcontext-core/appserver"
	"github.com/pocketcontext-labs/pocketcontext-core/portablebackup"
	"github.com/pocketcontext-labs/pocketcontext-sites/internal/buildinfo"
)

const MaxPlatformArchive = 90 << 20
const HardMaxPlatformArchive int64 = 5 << 30
const maxSiteBlobBytes int64 = 50 << 20

var ErrPlatformArchiveLimit = errors.New("platform backup exceeds archive size limit")

func ClampPlatformArchiveLimit(limit int64) int64 {
	if limit <= 0 {
		return MaxPlatformArchive
	}
	if limit > HardMaxPlatformArchive {
		return HardMaxPlatformArchive
	}
	return limit
}

type Platform struct {
	Root, Live, Project, AppID, OwnerEmail string
	Objects                                Objects
}

type assetFile struct {
	ID         string
	StorageKey string
	SHA256     string
	Size       int64
}

func (p Platform) scratch() (string, error) { return os.MkdirTemp(p.Root, ".platform-backup-") }

func tableExists(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, name string) (bool, error) {
	var n int
	if err := q.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?", name).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

func (p Platform) WithArchive(ctx context.Context, send func(*os.File) error) error {
	return p.WithArchiveLimit(ctx, MaxPlatformArchive, send)
}

func (p Platform) WithArchiveLimit(ctx context.Context, maxBytes int64, send func(*os.File) error) error {
	maxBytes = ClampPlatformArchiveLimit(maxBytes)
	dir, err := p.scratch()
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)

	liveDB, err := openCopy(p.Live, false)
	if err != nil {
		return err
	}
	conn, err := liveDB.Conn(ctx)
	if err != nil {
		liveDB.Close()
		return err
	}
	var source string
	if err := conn.QueryRowContext(ctx, "SELECT app_id FROM _sites_drop_identity").Scan(&source); err != nil || source != p.AppID {
		conn.Close()
		liveDB.Close()
		return errors.New("source database identity mismatch")
	}
	var files []assetFile
	if hasBlobs, err := tableExists(ctx, conn, "site_blobs"); err == nil && hasBlobs {
		files, err = assetList(ctx, conn)
		if err != nil {
			conn.Close()
			liveDB.Close()
			return err
		}
	}
	conn.Close()
	liveDB.Close()

	projectDir := filepath.Dir(p.Project)
	excludeLocal := []string{"sites.db"}
	var extraLocal []portablebackup.ExtraFile

	// Hydrate any S3-only site blobs not currently cached on local disk.
	remoteDir := filepath.Join(dir, "remote")
	for _, f := range files {
		rel := "storage/" + f.StorageKey
		localPath := filepath.Join(projectDir, filepath.FromSlash(rel))
		needRemote := false
		if local, err := os.Open(localPath); err == nil {
			verifyErr := verifiedFile(io.Discard, local, f.Size, f.SHA256)
			local.Close()
			if verifyErr != nil {
				excludeLocal = append(excludeLocal, rel)
				needRemote = true
			}
		} else if errors.Is(err, os.ErrNotExist) {
			needRemote = true
		} else {
			return err
		}
		if !needRemote {
			continue
		}
		if p.Objects == nil {
			return fmt.Errorf("missing local site blob %s and object store unavailable", f.StorageKey)
		}
		if err := os.MkdirAll(remoteDir, 0700); err != nil {
			return err
		}
		reader, err := p.Objects.Get(ctx, f.SHA256)
		if err != nil {
			return err
		}
		dstPath := filepath.Join(remoteDir, f.ID+"-"+f.SHA256)
		dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			reader.Close()
			return err
		}
		verifyErr := verifiedFile(dst, reader, f.Size, f.SHA256)
		closeErr := errors.Join(reader.Close(), dst.Close())
		if verifyErr != nil || closeErr != nil {
			return errors.Join(verifyErr, closeErr)
		}
		extraLocal = append(extraLocal, portablebackup.ExtraFile{
			ZipPath:    rel,
			SourcePath: dstPath,
			StoreOnly:  true,
		})
	}

	outPath := filepath.Join(dir, "backup.zip")
	if err := portablebackup.Create(ctx, outPath, portablebackup.CreateOptions{
		App:                "sites",
		Version:            buildinfo.Version,
		LiveDB:             p.Live,
		LocalDir:           projectDir,
		ExcludeLocal:       excludeLocal,
		StoreLocalPrefixes: []string{"storage"},
		ExtraLocal:         extraLocal,
		MaxBytes:           maxBytes,
		TempDir:            dir,
		SanitizeDB:         sanitizeSitesExportDB,
	}); err != nil {
		if errors.Is(err, portablebackup.ErrArchiveTooLarge) {
			return ErrPlatformArchiveLimit
		}
		return err
	}

	out, err := os.Open(outPath)
	if err != nil {
		return err
	}
	defer out.Close()
	return send(out)
}

func assetList(ctx context.Context, conn *sql.Conn) ([]assetFile, error) {
	rows, err := conn.QueryContext(ctx, `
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
	var result []assetFile
	for rows.Next() {
		var f assetFile
		if err := rows.Scan(&f.SHA256, &f.Size); err != nil {
			return nil, err
		}
		if !digestID.MatchString(f.SHA256) || f.Size < 0 || f.Size > maxSiteBlobBytes {
			return nil, errors.New("invalid site blob metadata")
		}
		f.ID = f.SHA256[:12]
		f.StorageKey = "sites-blobs/" + f.SHA256[:2] + "/" + f.SHA256
		if !checkedPath(f.StorageKey) {
			return nil, errors.New("invalid site blob storage key")
		}
		result = append(result, f)
	}
	return result, rows.Err()
}

func platformID(job string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(job)))[:32] }

func (p Platform) StagePlatform(ctx context.Context, job, source string, body io.Reader) error {
	return p.StagePlatformLimit(ctx, job, source, body, MaxPlatformArchive)
}

func (p Platform) StagePlatformLimit(ctx context.Context, job, source string, body io.Reader, maxBytes int64) error {
	maxBytes = ClampPlatformArchiveLimit(maxBytes)
	dir, err := p.scratch()
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	input := filepath.Join(dir, "download.zip")
	f, err := os.Create(input)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(body, maxBytes+1))
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	if n > maxBytes {
		return ErrPlatformArchiveLimit
	}
	manifest, err := portablebackup.ReadManifest(input)
	if err != nil || manifest.Format != portablebackup.FormatV1 {
		return errors.New("unsupported portable backup archive format")
	}
	return p.stagePortableV1(ctx, dir, input, job, maxBytes)
}

func sanitizeSitesExportDB(ctx context.Context, dbPath string) error {
	db, err := openCopy(dbPath, false)
	if err != nil {
		return err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		_ = db.Close()
		return err
	}
	var hasTokenKey int
	_ = conn.QueryRowContext(ctx, "SELECT count(*) FROM pragma_table_info('users') WHERE name='tokenKey'").Scan(&hasTokenKey)
	_ = conn.Close()
	_ = db.Close()
	if hasTokenKey > 0 {
		if err := portablebackup.ScrubPocketBaseAuthSnapshot(ctx, dbPath); err != nil {
			return err
		}
	}
	db, err = openCopy(dbPath, false)
	if err != nil {
		return err
	}
	defer db.Close()
	conn, err = db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "PRAGMA trusted_schema = OFF"); err != nil {
		return err
	}
	// Scrub secrets and ephemeral tokens before leaving the host.
	for _, stmt := range []string{
		"UPDATE site_forms SET notify_webhook_url = '', notify_webhook_secret = '', webhook_last_status = 0, webhook_last_error = '', webhook_last_delivery_at = ''",
		"UPDATE sites_settings SET resend_api_key = ''",
		"UPDATE sites_settings SET form_challenge_secret = ''",
		"DELETE FROM analytics_salts",
		"DELETE FROM site_upload_links",
		"DELETE FROM sites_idempotency",
	} {
		_, _ = conn.ExecContext(ctx, stmt)
	}
	_, err = conn.ExecContext(ctx, "VACUUM")
	return err
}

func (p Platform) stagePortableV1(ctx context.Context, dir, input, job string, maxBytes int64) error {
	extractDir := filepath.Join(dir, "extracted")
	extracted, err := portablebackup.ExtractAndValidate(ctx, input, extractDir, portablebackup.ExtractOptions{
		ExpectedApp: "sites",
		MaxBytes:    maxBytes,
		ValidateDB: func(dbPath string) error {
			return portablebackup.ValidateSafeSQLiteSchema(ctx, dbPath, portablebackup.SafeSchemaOptions{})
		},
	})
	if err != nil {
		if errors.Is(err, portablebackup.ErrArchiveTooLarge) {
			return ErrPlatformArchiveLimit
		}
		return err
	}

	target := filepath.Join(dir, "data.db")
	if err := os.Rename(extracted.DBPath, target); err != nil {
		return err
	}

	db, err := openCopy(target, false)
	if err != nil {
		return err
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "PRAGMA trusted_schema = OFF"); err != nil {
		return err
	}

	hasCollections, err := tableExists(ctx, conn, "_collections")
	if err != nil || !hasCollections {
		return errors.New("restored database is missing PocketBase schema")
	}
	hasUsers, err := tableExists(ctx, conn, "users")
	if err != nil || !hasUsers {
		return errors.New("restored database is missing users table")
	}

	var priorAppID string
	if hasIdentity, err := tableExists(ctx, conn, "_sites_drop_identity"); err == nil && hasIdentity {
		_ = conn.QueryRowContext(ctx, "SELECT coalesce(min(app_id), '') FROM _sites_drop_identity").Scan(&priorAppID)
	}

	var files []assetFile
	if hasBlobs, err := tableExists(ctx, conn, "site_blobs"); err == nil && hasBlobs {
		files, err = assetList(ctx, conn)
		if err != nil {
			return err
		}
		for _, f := range files {
			full := filepath.Join(extracted.LocalDir, "storage", filepath.FromSlash(f.StorageKey))
			fd, err := os.Open(full)
			if err != nil {
				return fmt.Errorf("missing site blob %s in archive: %w", f.StorageKey, err)
			}
			err = verifiedFile(io.Discard, fd, f.Size, f.SHA256)
			_ = fd.Close()
			if err != nil {
				return fmt.Errorf("invalid site blob %s in archive: %w", f.StorageKey, err)
			}
		}
	}

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS _sites_drop_identity (app_id TEXT PRIMARY KEY NOT NULL); DELETE FROM _sites_drop_identity; INSERT INTO _sites_drop_identity(app_id) VALUES (?)", p.AppID); err != nil {
		return err
	}

	if email := strings.ToLower(strings.TrimSpace(p.OwnerEmail)); email != "" {
		var ownerID string
		if err := tx.QueryRowContext(ctx, "SELECT id FROM users ORDER BY created ASC, id ASC LIMIT 1").Scan(&ownerID); err == nil && ownerID != "" {
			if _, err := tx.ExecContext(ctx, "DELETE FROM users WHERE id != ?", ownerID); err != nil {
				return fmt.Errorf("prune extra users: %w", err)
			}
			if _, err := tx.ExecContext(ctx, "UPDATE users SET email = ? WHERE id = ?", email, ownerID); err != nil {
				return fmt.Errorf("reconcile owner email: %w", err)
			}
			if hasParams, err := tableExists(ctx, tx, "_params"); err == nil && hasParams {
				encoded, _ := json.Marshal(ownerID)
				if _, err := tx.ExecContext(ctx, "DELETE FROM _params WHERE id = 'hosted_owner_id'"); err != nil {
					return fmt.Errorf("clear legacy hosted owner id: %w", err)
				}
				if _, err := tx.ExecContext(ctx, "INSERT INTO _params(id, value, created, updated) VALUES(?, ?, strftime('%Y-%m-%d %H:%M:%fZ','now'), strftime('%Y-%m-%d %H:%M:%fZ','now')) ON CONFLICT(id) DO UPDATE SET value=excluded.value", appserver.HostedOwnerIDParamKey, string(encoded)); err != nil {
					return fmt.Errorf("reconcile hosted owner id: %w", err)
				}
			}
		}
	}
	if hasSuperusers, err := tableExists(ctx, tx, "_superusers"); err == nil && hasSuperusers {
		if _, err := tx.ExecContext(ctx, "DELETE FROM _superusers"); err != nil {
			return fmt.Errorf("clear superusers: %w", err)
		}
	}
	if priorAppID != p.AppID {
		if hasCopies, err := tableExists(ctx, tx, "_drop_workspace_copies"); err == nil && hasCopies {
			if _, err := tx.ExecContext(ctx, "DELETE FROM _drop_workspace_copies"); err != nil {
				return err
			}
		}
	}
	if _, err := tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS _sites_drop_restore_receipts (job TEXT PRIMARY KEY); INSERT OR IGNORE INTO _sites_drop_restore_receipts(job) VALUES(?)", job); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "PRAGMA journal_mode=DELETE"); err != nil {
		return err
	}
	conn.Close()
	db.Close()

	// Install verified link assets into projectDir/storage and rehydrate into S3 if attached.
	destStorage := filepath.Join(filepath.Dir(p.Project), "storage")
	for _, f := range files {
		src := filepath.Join(extracted.LocalDir, "storage", filepath.FromSlash(f.StorageKey))
		dst := filepath.Join(destStorage, filepath.FromSlash(f.StorageKey))
		if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
			return err
		}
		if err := copyFileAtomic(src, dst, 0600); err != nil {
			return err
		}
	}

	if err := os.RemoveAll(extractDir); err != nil {
		return err
	}
	if err := os.Remove(input); err != nil {
		return err
	}
	return p.finalizeStagedRestore(dir, target, job)
}

func (p Platform) finalizeStagedRestore(dir, target, job string) error {
	if err := synced(target); err != nil {
		return err
	}
	for name, value := range map[string]string{"id": platformID(job), "platform-job": job} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			return err
		}
		if err := synced(path); err != nil {
			return err
		}
	}
	if err := synced(dir); err != nil {
		return err
	}
	if err := os.Rename(dir, filepath.Join(p.Root, "owner-restore")); err != nil {
		return err
	}
	return synced(p.Root)
}

func copyFileAtomic(srcPath, dstPath string, mode os.FileMode) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()
	dir := filepath.Dir(dstPath)
	tmp, err := os.CreateTemp(dir, ".restore-file-")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(mode); err != nil {
		return err
	}
	if _, err := io.Copy(tmp, src); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		return err
	}
	ok = true
	return synced(dir)
}

func (p Platform) Applied(ctx context.Context, job string) (bool, error) {
	db, err := sql.Open("sqlite3", p.Live+"?mode=ro")
	if err != nil {
		return false, err
	}
	defer db.Close()
	var n int
	if err = db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE name='_sites_drop_restore_receipts'").Scan(&n); err != nil || n == 0 {
		return false, err
	}
	err = db.QueryRowContext(ctx, "SELECT count(*) FROM _sites_drop_restore_receipts WHERE job=?", job).Scan(&n)
	return n != 0, err
}

var _ = hex.EncodeToString
