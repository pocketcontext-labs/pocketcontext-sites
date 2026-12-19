//go:build linux && sites_drop

package workspacecopy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestPlatformBackupAndRestoreRoundTrip(t *testing.T) {
	root := t.TempDir()
	projectDir := filepath.Join(root, "project")
	liveDir := filepath.Join(root, "private", "live")
	assetBytes := []byte("fake-png-bytes-for-backup-test")
	sum := sha256.Sum256(assetBytes)
	shaHex := hex.EncodeToString(sum[:])
	_ = os.MkdirAll(filepath.Join(projectDir, "storage", "sites-blobs", shaHex[:2]), 0700)
	_ = os.MkdirAll(liveDir, 0700)
	if err := os.WriteFile(filepath.Join(projectDir, "storage", "sites-blobs", shaHex[:2], shaHex), assetBytes, 0600); err != nil {
		t.Fatal(err)
	}

	liveDB := filepath.Join(liveDir, "data.db")
	db, err := sql.Open("sqlite3", liveDB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		CREATE TABLE _collections (id TEXT PRIMARY KEY, name TEXT, type TEXT, options TEXT);
		CREATE TABLE _params (id TEXT PRIMARY KEY, value TEXT, created TEXT, updated TEXT);
		CREATE TABLE users (id TEXT PRIMARY KEY, email TEXT, tokenKey TEXT, created TEXT);
		CREATE TABLE _sites_drop_identity (app_id TEXT PRIMARY KEY NOT NULL);
		CREATE TABLE site_releases (id TEXT PRIMARY KEY, version INTEGER, message TEXT);
		CREATE TABLE site_files (id TEXT PRIMARY KEY, release_id TEXT, path TEXT, sha256 TEXT);
		CREATE TABLE site_blobs (id TEXT PRIMARY KEY, sha256 TEXT, size_bytes INTEGER);
		CREATE TABLE site_media (id TEXT PRIMARY KEY, sha256 TEXT, archived_at TEXT);
		CREATE TABLE sites_settings (id TEXT PRIMARY KEY, singleton TEXT, active_release_id TEXT, resend_api_key TEXT);
		CREATE TABLE site_forms (id TEXT PRIMARY KEY, slug TEXT, notify_webhook_url TEXT, notify_webhook_secret TEXT, webhook_last_status INTEGER, webhook_last_error TEXT, webhook_last_delivery_at TEXT);
		CREATE TABLE analytics_salts (utc_day TEXT PRIMARY KEY, salt_hex TEXT);
		CREATE TABLE site_upload_links (id TEXT PRIMARY KEY, token_hash TEXT);
		CREATE TABLE sites_idempotency (id TEXT PRIMARY KEY);
		INSERT INTO users VALUES ('u1', 'old@example.test', 'tok1', '2026-01-01');
		INSERT INTO _sites_drop_identity VALUES ('d-111111111111111');
		INSERT INTO site_releases VALUES ('r1', 1, 'initial launch');
		INSERT INTO site_files VALUES ('f1', 'r1', '/index.html', '` + shaHex + `');
		INSERT INTO site_blobs VALUES ('b1', '` + shaHex + `', 0);
		INSERT INTO sites_settings VALUES ('s1', 'default', 'r1', 're_secret_key');
		INSERT INTO site_forms VALUES ('fm1', 'contact', 'https://hooks.slack.com/secret', 'whsec_secret', 202, '', '2026-12-10T00:00:00Z');
		INSERT INTO analytics_salts VALUES ('2026-12-10', 'secret_salt');
	`); err != nil {
		t.Fatal(err)
	}
	_, _ = db.Exec(`UPDATE site_blobs SET size_bytes = ? WHERE id = 'b1'`, len(assetBytes))
	_ = db.Close()

	src := Platform{
		Root:       root,
		Live:       liveDB,
		Project:    filepath.Join(projectDir, "sites.db"),
		AppID:      "d-111111111111111",
		OwnerEmail: "old@example.test",
	}
	var buf bytes.Buffer
	if err := src.WithArchive(context.Background(), func(f *os.File) error {
		_, err := buf.ReadFrom(f)
		return err
	}); err != nil {
		t.Fatalf("WithArchive: %v", err)
	}

	// Stage into a fresh destination Drop app and verify published status & asset preserved.
	dstRoot := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dstRoot, "project"), 0700)
	dst := Platform{
		Root:       dstRoot,
		Live:       filepath.Join(dstRoot, "private", "live", "data.db"),
		Project:    filepath.Join(dstRoot, "project", "sites.db"),
		AppID:      "d-222222222222222",
		OwnerEmail: "new@example.test",
	}
	if err := dst.StagePlatform(context.Background(), "job-1", "backup", bytes.NewReader(buf.Bytes())); err != nil {
		t.Fatalf("StagePlatform: %v", err)
	}
	restoredDB := filepath.Join(dstRoot, "owner-restore", "data.db")
	rdb, err := sql.Open("sqlite3", restoredDB)
	if err != nil {
		t.Fatal(err)
	}
	defer rdb.Close()
	var email, msg, appID, webhook, webhookSecret, resendKey string
	var saltCount int
	_ = rdb.QueryRow("SELECT email FROM users").Scan(&email)
	_ = rdb.QueryRow("SELECT message FROM site_releases WHERE id='r1'").Scan(&msg)
	_ = rdb.QueryRow("SELECT app_id FROM _sites_drop_identity").Scan(&appID)
	_ = rdb.QueryRow("SELECT notify_webhook_url, notify_webhook_secret FROM site_forms WHERE id='fm1'").Scan(&webhook, &webhookSecret)
	_ = rdb.QueryRow("SELECT resend_api_key FROM sites_settings WHERE id='s1'").Scan(&resendKey)
	_ = rdb.QueryRow("SELECT count(*) FROM analytics_salts").Scan(&saltCount)
	if email != "new@example.test" || msg != "initial launch" || appID != "d-222222222222222" {
		t.Fatalf("unexpected restored state: email=%q msg=%q appID=%q", email, msg, appID)
	}
	if webhook != "" || webhookSecret != "" || resendKey != "" || saltCount != 0 {
		t.Fatalf("secrets were not scrubbed: webhook=%q webhookSecret=%q resend=%q salts=%d", webhook, webhookSecret, resendKey, saltCount)
	}
	gotAsset, err := os.ReadFile(filepath.Join(dstRoot, "project", "storage", "sites-blobs", shaHex[:2], shaHex))
	if err != nil || !bytes.Equal(gotAsset, assetBytes) {
		t.Fatalf("restored asset mismatch: err=%v", err)
	}
}
