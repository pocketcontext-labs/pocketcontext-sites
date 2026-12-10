# Origin and maintenance

PocketContext Sites (`pocketcontext-sites`) was derived from
`pocketcontext-labs/pocketcontext-template` (`0.6.0`) on `pocketcontext-core`
`v0.4.3` with unified PocketContext Drop guest (`sites_drop`), `custom_domain_v1`
isolation, and `drop-backup/v1` portable backup patterns from `pocketcontext-links`,
`pocketcontext-forms`, `pocketcontext-atlas`, and `pocketcontext-crew`.

- **Kept:** `pocketcontext-core` single-binary architecture, sync-safe SQLite
  handling, local/tunnel/native-HTTPS/hosted serving, MCP + OAuth 2.1,
  vendored SQL/search server in `internal/pocketcontext/`, `build-tags.txt`,
  `tests/identity_check.py`, and `tests/name_check.py`.
- **Renamed:** All template identity fields, executable (`pocketcontext-sites`),
  default port (`8106`), environment prefix (`POCKETCONTEXT_SITES_*`), skill,
  installer, and workflow names.
- **Replaced:** The placeholder data model was replaced from scratch with
  static-site collections (`site_blobs`, `site_releases`, `site_files`,
  `site_media`, `site_redirects`, `site_upload_links`, `site_forms`,
  `site_submissions`, `analytics_events`, `analytics_daily_pages`,
  `analytics_daily_dims`, `analytics_salts`, `sites_settings`, `sites_events`,
  `sites_idempotency`), custom owner/agent APIs, a clean-room Rybbit-style
  SQLite analytics engine with RAM buffering, built-in contact form endpoints,
  strict custom-domain static serving, and a Vite + React 19 + UI SDK Studio UI.
- **Added:** Unified Linux/amd64 PocketContext Drop guest (`sites_drop`),
  `custom_domain_v1` dedicated static site routing, pre-freeze analytics flush
  in the embedded Litestream supervisor, `dropfiles` S3 blob storage,
  `platform_backup_v1`, and CLI/HTTP portable `drop-backup/v1` backup/restore.

Security fixes in `pocketcontext-template`, `pocketcontext-core`,
`pocketcontext-links`, `pocketcontext-forms`, `pocketcontext-atlas`,
`pocketcontext-crew`, and `internal/pocketcontext/` must be reviewed and ported
deliberately.
