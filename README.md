# PocketContext Sites

Single-binary static websites, immutable releases with instant rollback, Media Library, clean-room Rybbit-style SQLite analytics, and built-in contact/lead form endpoints built on [pocketcontext-core](https://github.com/pocketcontext-labs/pocketcontext-core) (`v0.4.3`), with a Vite + React 19 + [UI SDK](https://ui-sdk.dev/) web app frontend and unified PocketContext Drop guest support. Licensed under the [MIT License](LICENSE).

## Features

- **Immutable releases & instant rollback**: Content-addressed blobs (`storage/sites-blobs/` + `s3_replica`) with atomic multi-file deploys (`release.publish`), single-file edits/patches (`file.put`, `file.patch`), one-time ZIP/blob upload links (`PUT /api/sites/upload/{token}`), clean URLs, custom `404.html`, and `301`/`302` redirects.
- **Media Library**: Drag-and-drop photos, screenshots, or `cv.pdf` in the PocketContext Sites app; AI agents discover them via `media.list` and bind them directly into releases by `media_id` with zero re-upload.
- **Clean-room first-party analytics**: Auto-injected lightweight `< 2.5 KB` script (`/_s/m.js`, zero cookies, SPA-ready), live 5-minute visitor counter, bounded in-RAM event buffer flushed in SQLite transactions and before Drop `suspend`/`terminate` hooks, daily rollups, and `CF-IPCountry` geolocation.
- **Built-in contact/lead forms**: Pre-created `POST /_s/forms/contact` endpoint supporting JSON and zero-JS HTML `<form>`, honeypot + rate-limiting, Inbox triage, outgoing webhooks (Slack/Discord/ntfy/generic), and optional Resend alerts.
- **Strict origin isolation & MCP OAuth 2.1**: `DROP_CUSTOM_DOMAIN` serves only public static files and `/_s/*`; the PocketContext Sites app and MCP (`sites_read`, `sites_write`, `sites_query`, `sites_search`, `sites_schema`) remain private on `DROP_DOMAIN`.

## Quick start

```sh
make ui
make build
./bin/pocketcontext-sites init --db ./sites.db
./bin/pocketcontext-sites open --db ./sites.db
```

## License

MIT — see [LICENSE](LICENSE).
