package appconfig

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pocketcontext-labs/pocketcontext-core/appserver/routepolicytest"
	"github.com/pocketcontext-labs/pocketcontext-sites/internal/pocketcontext/server"
	"github.com/pocketcontext-labs/pocketcontext-sites/internal/pocketcontext/sqlread"
)

var sqliteTagOptions = map[string]string{
	"sqlite_math_functions": "ENABLE_MATH_FUNCTIONS",
	"sqlite_percentile":     "ENABLE_PERCENTILE",
	"sqlite_fts5":           "ENABLE_FTS5",
}

var forbiddenSQLiteTags = []string{"sqlite_icu", "icu", "sqlite_userauth", "sqlite_allow_uri_authority", "sqlite_secure_delete",
	"sqlite_secure_delete_fast", "sqlite_vacuum_full", "sqlite_vacuum_incr", "sqlite_foreign_keys", "sqlite_app_armor", "sqlite_os_trace"}

func buildTags(t *testing.T) map[string]bool {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "build-tags.txt"))
	if err != nil {
		t.Fatal(err)
	}
	tags := map[string]bool{}
	for _, tag := range strings.Split(strings.TrimSpace(string(data)), ",") {
		tags[tag] = true
	}
	return tags
}

func TestSQLiteCompileOptions(t *testing.T) {
	tags := buildTags(t)
	for tag := range sqliteTagOptions {
		if !tags[tag] {
			t.Errorf("build-tags.txt lacks %s", tag)
		}
	}
	for tag := range tags {
		if strings.HasPrefix(tag, "sqlite_") {
			if _, known := sqliteTagOptions[tag]; !known {
				t.Errorf("build-tags.txt enables %s, which this test does not check", tag)
			}
		}
	}
	for _, tag := range forbiddenSQLiteTags {
		if tags[tag] {
			t.Errorf("build-tags.txt must not enable %s", tag)
		}
	}

	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	rows, err := db.Query("SELECT compile_options FROM pragma_compile_options")
	if err != nil {
		t.Fatal(err)
	}
	options := map[string]bool{}
	for rows.Next() {
		var option string
		if err := rows.Scan(&option); err != nil {
			t.Fatal(err)
		}
		option, _, _ = strings.Cut(option, "=")
		options[option] = true
	}
	rows.Close()
	for tag, option := range sqliteTagOptions {
		if option != "" && !options[option] {
			t.Errorf("%s: compile option %s missing", tag, option)
		}
	}
	for _, option := range []string{"USER_AUTHENTICATION", "SECURE_DELETE", "ENABLE_ICU", "DEFAULT_FOREIGN_KEYS", "ENABLE_API_ARMOR"} {
		if options[option] {
			t.Errorf("unexpected compile option %s", option)
		}
	}
	for _, statement := range []string{
		"SELECT round(sqrt(16) + pi(), 2)",
		"SELECT median(value) FROM json_each('[1,2,9]')",
		"CREATE VIRTUAL TABLE probe_fts USING fts5(body)",
		"CREATE TABLE probe(id INTEGER PRIMARY KEY, v)",
		"INSERT INTO probe(v) VALUES (1), (2)",
		"SELECT count(*) FROM pragma_function_list",
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Errorf("%s: %v", statement, err)
		}
	}
}

func TestPublicRoutePolicy(t *testing.T) {
	route := PublicRoute(nil)
	cases := append(routepolicytest.CommonDenied(),
		routepolicytest.Case{Method: "GET", Path: "/", Allow: true},
		routepolicytest.Case{Method: "GET", Path: "/about", Allow: true},
		routepolicytest.Case{Method: "GET", Path: "/_s/m.js", Allow: true},
		routepolicytest.Case{Method: "POST", Path: "/_s/e", Allow: true},
		routepolicytest.Case{Method: "GET", Path: "/_s/forms/contact/challenge", Allow: true},
		routepolicytest.Case{Method: "GET", Path: "/_s/forms/BAD!/challenge", Allow: false},
		routepolicytest.Case{Method: "POST", Path: "/_s/forms/contact/challenge", Allow: false},
		routepolicytest.Case{Method: "POST", Path: "/_s/forms/contact", Allow: true},
		routepolicytest.Case{Method: "POST", Path: "/_s/forms/BAD!", Allow: false},
		routepolicytest.Case{Method: "PUT", Path: "/api/sites/upload/0123456789abcdef0123456789abcdef", Allow: true},
		routepolicytest.Case{Method: "PUT", Path: "/api/sites/upload/short", Allow: false},
		routepolicytest.Case{Method: "POST", Path: "/api/sites/read", Allow: true},
		routepolicytest.Case{Method: "POST", Path: "/api/sites/write", Allow: true},
		routepolicytest.Case{Method: "POST", Path: "/api/sites/agent-write", Allow: true},
		routepolicytest.Case{Method: "POST", Path: "/api/sites/media", Allow: true},
		routepolicytest.Case{Method: "GET", Path: "/api/collections/site_forms/records", Allow: false},
		routepolicytest.Case{Method: "GET", Path: "/api/files/abc/def/ghi", Allow: false},
	)
	routepolicytest.Check(t, route, cases)
}

func TestSQLReaderDeniesSQLiteInternalsAndSecrets(t *testing.T) {
	cfg, err := server.LoadConfig(filepath.Join("..", "..", "server.json"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "data.db")
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`PRAGMA journal_mode=WAL;
		CREATE TABLE users(id TEXT PRIMARY KEY, email TEXT, password TEXT, tokenKey TEXT);
		CREATE TABLE site_releases(id TEXT PRIMARY KEY, version INTEGER, status TEXT, message TEXT, file_count INTEGER, total_bytes INTEGER, manifest_sha256 TEXT, parent_release_id TEXT, actor TEXT, reported_agent TEXT, published_at TEXT, created TEXT, updated TEXT);
		CREATE TABLE site_files(id TEXT PRIMARY KEY, release_id TEXT, path TEXT, sha256 TEXT, content_type TEXT, size_bytes INTEGER, is_html INTEGER, text_excerpt TEXT, created TEXT, updated TEXT);
		CREATE TABLE site_blobs(id TEXT PRIMARY KEY, sha256 TEXT, size_bytes INTEGER, content_type TEXT, local_present INTEGER, s3_synced INTEGER, last_accessed_at TEXT, created TEXT, updated TEXT);
		CREATE TABLE site_media(id TEXT PRIMARY KEY, filename TEXT, suggested_path TEXT, sha256 TEXT, content_type TEXT, size_bytes INTEGER, width INTEGER, height INTEGER, alt_text TEXT, archived_at TEXT, created TEXT, updated TEXT);
		CREATE TABLE site_redirects(id TEXT PRIMARY KEY, source_path TEXT, destination TEXT, status_code INTEGER, enabled INTEGER, created TEXT, updated TEXT);
		CREATE TABLE site_forms(id TEXT PRIMARY KEY, slug TEXT, name TEXT, enabled INTEGER, honeypot_field TEXT, min_submit_ms INTEGER, require_challenge INTEGER, blocked_domains TEXT, success_redirect TEXT, notify_webhook_url TEXT, notify_webhook_secret TEXT, notify_webhook_format TEXT, notify_email_to TEXT, webhook_last_status INTEGER, webhook_last_error TEXT, webhook_last_delivery_at TEXT, created TEXT, updated TEXT);
		CREATE TABLE site_submissions(id TEXT PRIMARY KEY, form_id TEXT, form_slug TEXT, status TEXT, sender_name TEXT, sender_email TEXT, summary TEXT, payload_json TEXT, page_path TEXT, country TEXT, ip_hash TEXT, spam_reason TEXT, created TEXT, updated TEXT);
		CREATE TABLE analytics_events(id TEXT PRIMARY KEY, ts INTEGER, event_type TEXT, event_name TEXT, path TEXT, visitor_hash TEXT, session_hash TEXT, is_new_session INTEGER, duration_ms INTEGER, referrer_host TEXT, utm_source TEXT, utm_medium TEXT, utm_campaign TEXT, country TEXT, device_type TEXT, os TEXT, browser TEXT, props_json TEXT, created TEXT);
		CREATE TABLE analytics_daily_pages(id TEXT PRIMARY KEY, day TEXT, path TEXT, pageviews INTEGER, unique_visitors INTEGER, entries INTEGER, bounces INTEGER, total_duration_ms INTEGER, created TEXT, updated TEXT);
		CREATE TABLE analytics_daily_dims(id TEXT PRIMARY KEY, day TEXT, dim_type TEXT, dim_value TEXT, hits INTEGER, unique_visitors INTEGER, created TEXT, updated TEXT);
		CREATE TABLE analytics_salts(id TEXT PRIMARY KEY, utc_day TEXT, salt_hex TEXT);
		CREATE TABLE sites_settings(id TEXT PRIMARY KEY, singleton TEXT, active_release_id TEXT, resend_api_key TEXT, form_challenge_secret TEXT);
		CREATE TABLE sites_events(id TEXT PRIMARY KEY, event_type TEXT, actor TEXT, reported_agent TEXT, release_id TEXT, detail_json TEXT, created TEXT);
		INSERT INTO users VALUES ('u1', 'a@b.test', 'hash', 'tok');
		INSERT INTO site_forms VALUES ('f1', 'contact', 'Contact', 1, '_hp', 1500, 1, 'spam.test', '', 'https://hooks.slack.com/secret', 'whsec_supersecret', 'slack', 'a@b.test', 202, '', '2026-12-10T00:00:00Z', '2026-12-10', '2026-12-10');
		INSERT INTO sites_settings VALUES ('s1', 'default', '', 're_secret', 'ch_secret');
		INSERT INTO analytics_salts VALUES ('salt1', '2026-12-10', 'deadbeef');
	`); err != nil {
		t.Fatal(err)
	}
	queryCfg := sqlread.Config{Tables: cfg.Tables, Timeout: time.Duration(cfg.TimeoutMS) * time.Millisecond, MaxRows: cfg.MaxRows, MaxBytes: cfg.MaxBytes}
	reader, err := sqlread.New(path, queryCfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// Allowed query
	res, err := reader.Query(ctx, "SELECT slug, name, require_challenge, blocked_domains FROM site_forms")
	if err != nil || len(res.Rows) != 1 {
		t.Fatalf("allowed query failed: err=%v rows=%d", err, len(res.Rows))
	}
	// Denied queries (secrets, internal tables, sqlite metadata, writes)
	denied := []string{
		"SELECT * FROM users",
		"SELECT notify_webhook_url FROM site_forms",
		"SELECT notify_webhook_secret FROM site_forms",
		"SELECT * FROM sites_settings",
		"SELECT * FROM analytics_salts",
		"SELECT * FROM sqlite_schema",
		"SELECT * FROM pragma_table_info('site_forms')",
		"DELETE FROM site_forms",
	}
	for _, q := range denied {
		if _, err := reader.Query(ctx, q); err == nil {
			t.Errorf("query should have been denied: %s", q)
		}
	}
}
