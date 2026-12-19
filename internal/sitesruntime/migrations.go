package sitesruntime

import (
	"fmt"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
)

func init() {
	core.AppMigrations.Register(func(app core.App) error {
		if err := ensureSitesCollections(app); err != nil {
			return err
		}
		if err := ensureDefaultSettings(app); err != nil {
			return err
		}
		return ensureDefaultContactForm(app)
	}, func(app core.App) error {
		for _, name := range []string{
			"sites_idempotency",
			"sites_events",
			"sites_settings",
			"analytics_salts",
			"analytics_daily_dims",
			"analytics_daily_pages",
			"analytics_events",
			"site_submissions",
			"site_forms",
			"site_upload_links",
			"site_redirects",
			"site_media",
			"site_files",
			"site_releases",
			"site_blobs",
		} {
			if col, err := app.FindCollectionByNameOrId(name); err == nil {
				_ = app.Delete(col)
			}
		}
		return nil
	}, "1820000100_sites_schema.js")

	core.AppMigrations.Register(func(app core.App) error {
		return ensureFormAntiSpamSchema(app)
	}, func(app core.App) error {
		return nil
	}, "1820000200_form_antispam.js")

	core.AppMigrations.Register(func(app core.App) error {
		return ensureFormWebhookSigningSchema(app)
	}, func(app core.App) error {
		return nil
	}, "1820000300_form_webhook_signing.js")
}

func signedInRule() *string {
	s := "@request.auth.id != '' && @request.auth.collectionName = 'users'"
	return &s
}

func ensureBaseCollection(app core.App, name string, readable bool, configure func(c *core.Collection)) error {
	if _, err := app.FindCollectionByNameOrId(name); err == nil {
		return nil
	}
	c := core.NewBaseCollection(name)
	if readable {
		c.ListRule = signedInRule()
		c.ViewRule = signedInRule()
	}
	// All writes go through Go handlers (/api/sites/*) or internal runtime code.
	c.CreateRule = nil
	c.UpdateRule = nil
	c.DeleteRule = nil
	configure(c)
	c.Fields.Add(&core.AutodateField{Name: "created", OnCreate: true})
	c.Fields.Add(&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true})
	return app.Save(c)
}

func ensureSitesCollections(app core.App) error {
	if err := ensureBaseCollection(app, "site_blobs", true, func(c *core.Collection) {
		c.Fields.Add(
			&core.TextField{Name: "sha256", Required: true},
			&core.NumberField{Name: "size_bytes", OnlyInt: true},
			&core.TextField{Name: "content_type"},
			&core.BoolField{Name: "local_present"},
			&core.BoolField{Name: "s3_synced"},
			&core.TextField{Name: "last_accessed_at"},
		)
		c.Indexes = types.JSONArray[string]{
			"CREATE UNIQUE INDEX idx_site_blobs_sha256 ON site_blobs (sha256)",
		}
	}); err != nil {
		return fmt.Errorf("create site_blobs: %w", err)
	}

	if err := ensureBaseCollection(app, "site_releases", true, func(c *core.Collection) {
		c.Fields.Add(
			&core.NumberField{Name: "version", OnlyInt: true},
			&core.TextField{Name: "status", Required: true},
			&core.TextField{Name: "message"},
			&core.NumberField{Name: "file_count", OnlyInt: true},
			&core.NumberField{Name: "total_bytes", OnlyInt: true},
			&core.TextField{Name: "manifest_sha256"},
			&core.TextField{Name: "parent_release_id"},
			&core.TextField{Name: "actor"},
			&core.TextField{Name: "reported_agent"},
			&core.TextField{Name: "published_at"},
		)
		c.Indexes = types.JSONArray[string]{
			"CREATE UNIQUE INDEX idx_site_releases_version ON site_releases (version)",
		}
	}); err != nil {
		return fmt.Errorf("create site_releases: %w", err)
	}

	if err := ensureBaseCollection(app, "site_files", true, func(c *core.Collection) {
		c.Fields.Add(
			&core.TextField{Name: "release_id", Required: true},
			&core.TextField{Name: "path", Required: true},
			&core.TextField{Name: "sha256", Required: true},
			&core.TextField{Name: "content_type"},
			&core.NumberField{Name: "size_bytes", OnlyInt: true},
			&core.BoolField{Name: "is_html"},
			&core.TextField{Name: "text_excerpt"},
		)
		c.Indexes = types.JSONArray[string]{
			"CREATE UNIQUE INDEX idx_site_files_rel_path ON site_files (release_id, path)",
			"CREATE INDEX idx_site_files_sha256 ON site_files (sha256)",
		}
	}); err != nil {
		return fmt.Errorf("create site_files: %w", err)
	}

	if err := ensureBaseCollection(app, "site_media", true, func(c *core.Collection) {
		c.Fields.Add(
			&core.TextField{Name: "filename", Required: true},
			&core.TextField{Name: "suggested_path", Required: true},
			&core.TextField{Name: "sha256", Required: true},
			&core.TextField{Name: "content_type"},
			&core.NumberField{Name: "size_bytes", OnlyInt: true},
			&core.NumberField{Name: "width", OnlyInt: true},
			&core.NumberField{Name: "height", OnlyInt: true},
			&core.TextField{Name: "alt_text"},
			&core.TextField{Name: "archived_at"},
		)
		c.Indexes = types.JSONArray[string]{
			"CREATE INDEX idx_site_media_archived ON site_media (archived_at)",
		}
	}); err != nil {
		return fmt.Errorf("create site_media: %w", err)
	}

	if err := ensureBaseCollection(app, "site_redirects", true, func(c *core.Collection) {
		c.Fields.Add(
			&core.TextField{Name: "source_path", Required: true},
			&core.TextField{Name: "destination", Required: true},
			&core.NumberField{Name: "status_code", OnlyInt: true},
			&core.BoolField{Name: "enabled"},
		)
		c.Indexes = types.JSONArray[string]{
			"CREATE UNIQUE INDEX idx_site_redirects_source ON site_redirects (source_path)",
		}
	}); err != nil {
		return fmt.Errorf("create site_redirects: %w", err)
	}

	if err := ensureBaseCollection(app, "site_upload_links", false, func(c *core.Collection) {
		c.Fields.Add(
			&core.TextField{Name: "token_hash", Required: true},
			&core.TextField{Name: "kind", Required: true},
			&core.TextField{Name: "release_id"},
			&core.TextField{Name: "expected_sha256"},
			&core.NumberField{Name: "max_bytes", OnlyInt: true},
			&core.TextField{Name: "expires_at", Required: true},
			&core.TextField{Name: "used_at"},
		)
		c.Indexes = types.JSONArray[string]{
			"CREATE UNIQUE INDEX idx_site_upload_links_hash ON site_upload_links (token_hash)",
		}
	}); err != nil {
		return fmt.Errorf("create site_upload_links: %w", err)
	}

	if err := ensureBaseCollection(app, "site_forms", true, func(c *core.Collection) {
		c.Fields.Add(
			&core.TextField{Name: "slug", Required: true},
			&core.TextField{Name: "name", Required: true},
			&core.BoolField{Name: "enabled"},
			&core.TextField{Name: "honeypot_field"},
			&core.NumberField{Name: "min_submit_ms", OnlyInt: true},
			&core.BoolField{Name: "require_challenge"},
			&core.TextField{Name: "blocked_domains", Max: 16384},
			&core.TextField{Name: "success_redirect"},
			&core.TextField{Name: "notify_webhook_url", Hidden: true},
			&core.TextField{Name: "notify_webhook_secret", Hidden: true},
			&core.TextField{Name: "notify_webhook_format"},
			&core.TextField{Name: "notify_email_to"},
			&core.NumberField{Name: "webhook_last_status", OnlyInt: true},
			&core.TextField{Name: "webhook_last_error", Max: 512},
			&core.TextField{Name: "webhook_last_delivery_at", Max: 64},
		)
		c.Indexes = types.JSONArray[string]{
			"CREATE UNIQUE INDEX idx_site_forms_slug ON site_forms (slug)",
		}
	}); err != nil {
		return fmt.Errorf("create site_forms: %w", err)
	}

	if err := ensureBaseCollection(app, "site_submissions", true, func(c *core.Collection) {
		c.Fields.Add(
			&core.TextField{Name: "form_id", Required: true},
			&core.TextField{Name: "form_slug", Required: true},
			&core.TextField{Name: "status", Required: true},
			&core.TextField{Name: "sender_name"},
			&core.TextField{Name: "sender_email"},
			&core.TextField{Name: "summary"},
			&core.TextField{Name: "payload_json", Max: 65536},
			&core.TextField{Name: "page_path"},
			&core.TextField{Name: "country"},
			&core.TextField{Name: "ip_hash"},
			&core.TextField{Name: "spam_reason"},
		)
		c.Indexes = types.JSONArray[string]{
			"CREATE INDEX idx_site_submissions_form_status ON site_submissions (form_slug, status, created)",
			"CREATE INDEX idx_site_submissions_status_email ON site_submissions (status, sender_email)",
		}
	}); err != nil {
		return fmt.Errorf("create site_submissions: %w", err)
	}

	if err := ensureBaseCollection(app, "analytics_events", true, func(c *core.Collection) {
		c.Fields.Add(
			&core.NumberField{Name: "ts", OnlyInt: true},
			&core.TextField{Name: "event_type", Required: true},
			&core.TextField{Name: "event_name"},
			&core.TextField{Name: "path"},
			&core.TextField{Name: "visitor_hash"},
			&core.TextField{Name: "session_hash"},
			&core.BoolField{Name: "is_new_session"},
			&core.NumberField{Name: "duration_ms", OnlyInt: true},
			&core.TextField{Name: "referrer_host"},
			&core.TextField{Name: "utm_source"},
			&core.TextField{Name: "utm_medium"},
			&core.TextField{Name: "utm_campaign"},
			&core.TextField{Name: "country"},
			&core.TextField{Name: "device_type"},
			&core.TextField{Name: "os"},
			&core.TextField{Name: "browser"},
			&core.TextField{Name: "props_json", Max: 2048},
		)
		c.Indexes = types.JSONArray[string]{
			"CREATE INDEX idx_analytics_events_ts ON analytics_events (ts)",
			"CREATE INDEX idx_analytics_events_type_ts ON analytics_events (event_type, ts)",
			"CREATE INDEX idx_analytics_events_path_ts ON analytics_events (path, ts)",
		}
	}); err != nil {
		return fmt.Errorf("create analytics_events: %w", err)
	}

	if err := ensureBaseCollection(app, "analytics_daily_pages", true, func(c *core.Collection) {
		c.Fields.Add(
			&core.TextField{Name: "day", Required: true},
			&core.TextField{Name: "path", Required: true},
			&core.NumberField{Name: "pageviews", OnlyInt: true},
			&core.NumberField{Name: "unique_visitors", OnlyInt: true},
			&core.NumberField{Name: "entries", OnlyInt: true},
			&core.NumberField{Name: "bounces", OnlyInt: true},
			&core.NumberField{Name: "total_duration_ms", OnlyInt: true},
		)
		c.Indexes = types.JSONArray[string]{
			"CREATE UNIQUE INDEX idx_analytics_daily_pages_day_path ON analytics_daily_pages (day, path)",
		}
	}); err != nil {
		return fmt.Errorf("create analytics_daily_pages: %w", err)
	}

	if err := ensureBaseCollection(app, "analytics_daily_dims", true, func(c *core.Collection) {
		c.Fields.Add(
			&core.TextField{Name: "day", Required: true},
			&core.TextField{Name: "dim_type", Required: true},
			&core.TextField{Name: "dim_value", Required: true},
			&core.NumberField{Name: "hits", OnlyInt: true},
			&core.NumberField{Name: "unique_visitors", OnlyInt: true},
		)
		c.Indexes = types.JSONArray[string]{
			"CREATE UNIQUE INDEX idx_analytics_daily_dims_key ON analytics_daily_dims (day, dim_type, dim_value)",
		}
	}); err != nil {
		return fmt.Errorf("create analytics_daily_dims: %w", err)
	}

	if err := ensureBaseCollection(app, "analytics_salts", false, func(c *core.Collection) {
		c.Fields.Add(
			&core.TextField{Name: "utc_day", Required: true},
			&core.TextField{Name: "salt_hex", Required: true},
		)
		c.Indexes = types.JSONArray[string]{
			"CREATE UNIQUE INDEX idx_analytics_salts_day ON analytics_salts (utc_day)",
		}
	}); err != nil {
		return fmt.Errorf("create analytics_salts: %w", err)
	}

	if err := ensureBaseCollection(app, "sites_settings", false, func(c *core.Collection) {
		c.Fields.Add(
			&core.TextField{Name: "singleton", Required: true},
			&core.TextField{Name: "active_release_id"},
			&core.BoolField{Name: "analytics_enabled"},
			&core.BoolField{Name: "analytics_inject_script"},
			&core.NumberField{Name: "analytics_retention_days", OnlyInt: true},
			&core.BoolField{Name: "clean_urls"},
			&core.TextField{Name: "resend_api_key", Hidden: true},
			&core.TextField{Name: "resend_from_email"},
			&core.TextField{Name: "form_challenge_secret", Hidden: true},
			&core.TextField{Name: "mcp_redirect_exceptions", Max: 32768},
			&core.NumberField{Name: "revision", OnlyInt: true},
		)
		c.Indexes = types.JSONArray[string]{
			"CREATE UNIQUE INDEX idx_sites_settings_singleton ON sites_settings (singleton)",
		}
	}); err != nil {
		return fmt.Errorf("create sites_settings: %w", err)
	}

	if err := ensureBaseCollection(app, "sites_events", true, func(c *core.Collection) {
		c.Fields.Add(
			&core.TextField{Name: "event_type", Required: true},
			&core.TextField{Name: "actor"},
			&core.TextField{Name: "reported_agent"},
			&core.TextField{Name: "release_id"},
			&core.TextField{Name: "detail_json", Max: 16384},
		)
		c.Indexes = types.JSONArray[string]{
			"CREATE INDEX idx_sites_events_created ON sites_events (created)",
		}
	}); err != nil {
		return fmt.Errorf("create sites_events: %w", err)
	}

	if err := ensureBaseCollection(app, "sites_idempotency", false, func(c *core.Collection) {
		c.Fields.Add(
			&core.TextField{Name: "key", Required: true},
			&core.TextField{Name: "op", Required: true},
			&core.TextField{Name: "response_json", Max: 65536},
			&core.TextField{Name: "expires_at", Required: true},
		)
		c.Indexes = types.JSONArray[string]{
			"CREATE UNIQUE INDEX idx_sites_idempotency_key ON sites_idempotency (key)",
		}
	}); err != nil {
		return fmt.Errorf("create sites_idempotency: %w", err)
	}

	return nil
}

func ensureDefaultSettings(app core.App) error {
	col, err := app.FindCollectionByNameOrId("sites_settings")
	if err != nil {
		return err
	}
	if _, err := app.FindFirstRecordByData("sites_settings", "singleton", "default"); err == nil {
		return nil
	}
	rec := core.NewRecord(col)
	rec.Set("singleton", "default")
	rec.Set("active_release_id", "")
	rec.Set("analytics_enabled", true)
	rec.Set("analytics_inject_script", true)
	rec.Set("analytics_retention_days", 30)
	rec.Set("clean_urls", true)
	rec.Set("resend_api_key", "")
	rec.Set("resend_from_email", "")
	rec.Set("mcp_redirect_exceptions", "[]")
	rec.Set("revision", 1)
	return app.Save(rec)
}

func ensureDefaultContactForm(app core.App) error {
	col, err := app.FindCollectionByNameOrId("site_forms")
	if err != nil {
		return err
	}
	if _, err := app.FindFirstRecordByData("site_forms", "slug", "contact"); err == nil {
		return nil
	}
	rec := core.NewRecord(col)
	rec.Set("slug", "contact")
	rec.Set("name", "Contact")
	rec.Set("enabled", true)
	rec.Set("honeypot_field", "_hp")
	rec.Set("min_submit_ms", 1500)
	rec.Set("success_redirect", "")
	rec.Set("notify_webhook_url", "")
	rec.Set("notify_webhook_format", "auto")
	rec.Set("notify_email_to", "")
	return app.Save(rec)
}

func ensureFormAntiSpamSchema(app core.App) error {
	if col, err := app.FindCollectionByNameOrId("site_forms"); err == nil {
		changed := false
		if col.Fields.GetByName("require_challenge") == nil {
			col.Fields.Add(&core.BoolField{Name: "require_challenge"})
			changed = true
		}
		if col.Fields.GetByName("blocked_domains") == nil {
			col.Fields.Add(&core.TextField{Name: "blocked_domains", Max: 16384})
			changed = true
		}
		if changed {
			if err := app.Save(col); err != nil {
				return fmt.Errorf("migrate site_forms anti-spam fields: %w", err)
			}
		}
	}
	if col, err := app.FindCollectionByNameOrId("sites_settings"); err == nil {
		if col.Fields.GetByName("form_challenge_secret") == nil {
			col.Fields.Add(&core.TextField{Name: "form_challenge_secret", Hidden: true})
			if err := app.Save(col); err != nil {
				return fmt.Errorf("migrate sites_settings challenge secret: %w", err)
			}
		}
	}
	if col, err := app.FindCollectionByNameOrId("site_submissions"); err == nil {
		const idx = "CREATE INDEX idx_site_submissions_status_email ON site_submissions (status, sender_email)"
		hasIdx := false
		for _, existing := range col.Indexes {
			if existing == idx {
				hasIdx = true
				break
			}
		}
		if !hasIdx {
			col.Indexes = append(col.Indexes, idx)
			if err := app.Save(col); err != nil {
				return fmt.Errorf("migrate site_submissions email index: %w", err)
			}
		}
	}
	return nil
}

func ensureFormWebhookSigningSchema(app core.App) error {
	if col, err := app.FindCollectionByNameOrId("site_forms"); err == nil {
		changed := false
		if col.Fields.GetByName("notify_webhook_secret") == nil {
			col.Fields.Add(&core.TextField{Name: "notify_webhook_secret", Hidden: true})
			changed = true
		}
		if col.Fields.GetByName("webhook_last_status") == nil {
			col.Fields.Add(&core.NumberField{Name: "webhook_last_status", OnlyInt: true})
			changed = true
		}
		if col.Fields.GetByName("webhook_last_error") == nil {
			col.Fields.Add(&core.TextField{Name: "webhook_last_error", Max: 512})
			changed = true
		}
		if col.Fields.GetByName("webhook_last_delivery_at") == nil {
			col.Fields.Add(&core.TextField{Name: "webhook_last_delivery_at", Max: 64})
			changed = true
		}
		if changed {
			if err := app.Save(col); err != nil {
				return fmt.Errorf("migrate site_forms webhook signing fields: %w", err)
			}
		}
	}
	return nil
}

func utcNowRFC3339() string {
	return time.Now().UTC().Format(time.RFC3339)
}
