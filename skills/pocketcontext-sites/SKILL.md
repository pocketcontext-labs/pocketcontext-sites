---
name: pocketcontext-sites
description: Build, publish, update, roll back, and inspect static websites, Media Library uploads, privacy-first analytics, and contact form submissions in PocketContext Sites via MCP.
---

# PocketContext Sites

PocketContext Sites is a single-owner static website workspace with immutable releases, instant rollbacks, a Media Library, auto-injected first-party analytics (`/_s/m.js`), and built-in contact/lead form endpoints (`POST /_s/forms/{slug}`).

## Important: Custom-Domain-Only Public Serving

By design (for domain security and accountability), PocketContext Sites **never** serves public static site pages or previews on the Drop app domain (`*.pocketcontext.store` / `app_url`). That hostname is strictly private for the PocketContext Sites app and MCP. **Never** tell the user to preview or visit their website on `app_url` or `drop_domain`.

## Golden Workflow (Local Preview → Sites MCP → Drop MCP Custom Domain)

1. **Inspect workspace state first:**
   - Call `sites_read` with `op: "workspace.info"` to learn `drop_app_id`, `custom_domain`, `site_url`, `public_status`, `manage_url`, active release, configured forms (default `contact`), and unread inbox count.
   - Call `sites_read` with `op: "media.list"` to see photos, PDFs, or brand assets the user already dropped into the Media Library.
   - If `custom_domain` is empty, let the user know upfront that you will build and preview locally first, publish to Sites, and then attach their custom domain on Drop to go live (requires their own domain and positive Drop credits; overdraft cannot be used for custom domains).
2. **Build & preview locally first:**
   - Author clean, self-contained HTML/CSS/JS locally (including Open Graph tags, `<link rel="icon">`, `/robots.txt`, `/sitemap.xml`, and a branded `/404.html`).
   - Start a local preview server on the user's machine (e.g., `python3 -m http.server`, `npx serve`, or `pnpm dev`) so the user can review and iterate on the site in their browser before publishing.
3. **Publish atomically to Sites (`release.publish`):**
   - Always use **trailing-slash-free clean URLs** in internal links (e.g., `/`, `/about`, `/work`, never `/about/`).
   - Bind Media Library uploads directly by `media_id` (e.g., `{"path": "/assets/headshot.jpg", "media_id": "..."}`) — never base64-reupload assets already in Media Library.
   - Include a clear commit `message` (e.g., `"Initial portfolio launch"`).
   - For compiled sites (`dist/`) larger than 2 MiB: zip `dist/`, call `sites_write(op: "upload_link.create", input: {"kind": "zip", "message": "..."})`, upload via `curl -fsS -X PUT --data-binary @dist.zip "<upload_url>"`, and activate via `sites_write(op: "release.activate", input: {"release_id": "..."})`.
4. **Connect the custom domain via Drop MCP (if `public_status == "awaiting_custom_domain"`):**
   - Do **not** claim the site is live until a custom domain is attached and active.
   - If the **PocketContext Drop MCP** is connected:
     1. Call `drop_read(what: "credits")` to verify the account has positive credits (custom domains require at least 1 prepaid day of positive credits; overdraft cannot be used). If credits are 0 or negative, guide the user to add credits on Drop's Credits page first.
     2. Call `drop_read(what: "custom_domain", app: drop_app_id)` to check whether a domain is already pending or configured.
     3. Ask the user for their domain (e.g. `example.com` or `www.example.com`) and call `drop_write(op: "custom_domain.set", input: {"app": drop_app_id, "hostname": "..."})`.
     4. Share the exact `required_records` (CNAME / TXT) returned by Drop so the user can save them in their DNS provider.
     5. Once the user confirms DNS is saved, call `drop_write(op: "custom_domain.check", input: {"app": drop_app_id})` until `state == "active"`, then share `https://<custom_domain>`.
   - If Drop MCP is not connected, share `manage_url` so the user can attach the domain in Drop Console.
5. **Instant single-file edits & rollbacks:**
   - Use `file.patch` (`path`, `target`, `replacement`) or `file.put` for fast surgical updates.
   - Use `release.rollback` (`release_id` or `version`) for instant `< 10 ms` atomic rollbacks.
6. **Contact / lead forms (zero backend code):**
   - A default `contact` form (`POST /_s/forms/contact`) is pre-created at boot.
   - Include a hidden honeypot field `<input type="text" name="_hp" tabindex="-1" autocomplete="off" style="display:none">` and submit via progressive `fetch("/_s/forms/contact", {method: "POST", headers: {"Content-Type": "application/json", "Accept": "application/json"}, body: JSON.stringify({name, email, message, _hp: ""})})` with a graceful fallback to native `<form method="POST" action="/_s/forms/contact">`.
   - Read and triage messages via `sites_read(op: "submissions.list")` and `sites_write(op: "submission.update", input: {"id": "...", "status": "read"})`.
7. **First-party analytics (auto-injected):**
   - Do **not** manually add `<script src="/_s/m.js">` — the server injects it automatically on HTML pages.
   - Optionally call `window.pcsites?.track("cv_download")` on important CTAs.
   - Query live visitors and traffic breakdowns via `sites_read(op: "analytics.summary", input: {"period": "24h"})` or run ad-hoc SQL with `sites_query`.

## Notifications & Security Boundaries
- **Resend email alerts, form webhooks, and cloud agent wake webhooks** have full UI / API / MCP parity:
  - Configure Resend with `sites_write(op: "settings.update", input: {"resend_api_key": "re_...", "resend_from_email": "alerts@yourdomain.com"})`.
  - Configure per-form alerts with `sites_write(op: "form.update", input: {"slug": "contact", "notify_webhook_url": "https://...", "notify_webhook_format": "auto", "notify_email_to": "you@example.com"})` and test with `sites_write(op: "form.test_alert", input: {"slug": "contact"})`.
  - Inspect/configure/test cloud agent wake webhooks with `sites_read(op: "wake_webhook.get")`, `sites_write(op: "wake_webhook.update", ...)`, and `sites_write(op: "wake_webhook.test", ...)`.
- Notification credentials (`resend_api_key`, `notify_webhook_url`, wake webhook URL/secret) are **write-only** — never returned in MCP reads, SQL queries, or portable backups.
- `sites_query` is strictly read-only SQL over the tables returned by `sites_schema`.
