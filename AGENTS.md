# PocketContext Sites

Single-owner static websites, immutable content-addressed releases with instant rollback, Media Library, first-party Rybbit-style SQLite analytics, and built-in contact/lead form endpoints workspace built as one Go binary (`pocketcontext-sites`) on `pocketcontext-core v0.4.3`, also shipping the Linux/amd64 PocketContext Drop guest (`pocketcontext-sites-drop-linux-amd64`) behind the `linux && sites_drop` build tag.

- Keep the project to `sites.db`, `storage/`, `pocketcontext-sites.json`, and the binary. Everything machine-specific belongs in the per-machine cache. Never open the synced database directly; always use `pocketcontext-core`'s copy-in + `VACUUM INTO` atomic write-back and explicit `recover`.
- All server hooks and migrations are native Go (zero PocketBase JSVM / goja; `internal/appconfig/hooks_test.go` enforces it).
- Auth stays on for every owner/agent route. When `DROP_CUSTOM_DOMAIN` is configured, requests on the custom domain are strictly restricted to public static site files, redirects, custom `404.html`, `/_s/m.js`, `POST /_s/e`, and `POST /_s/forms/{slug}`; the PocketContext Sites app, owner APIs, and Media Library stay private on `DROP_DOMAIN`.
- Maintain UI / API / MCP parity for the owner role across site settings, form alerts, Resend configuration, and wake webhooks. Notification credentials (`notify_webhook_url`, `resend_api_key`, wake webhook URL/secret) remain write-only (never readable via MCP/SQL and always scrubbed from `drop-backup/v1` portable backups) while configurable and testable via UI, API, and MCP.
- Custom domain management (Cloudflare, DNS, billing) lives exclusively in PocketContext Drop. Sites only reads `DROP_CUSTOM_DOMAIN` and the non-privileged `DROP_APP_MANAGE_URL` link.
- Keep `pocketcontext-core` pinned to an exact tag in `go.mod` (no `replace`). Keep `build-tags.txt` identical to `pocketcontext-core`.
- Keep `tests/name_check.py` and `tests/identity_check.py` passing on the repository and built binaries.
- Never commit `bin/`, `ui/dist/`, `drop/build/`, `internal/dropsupervisor/assets/litestream-linux-amd64.gz`, databases, secrets, or real user data.
