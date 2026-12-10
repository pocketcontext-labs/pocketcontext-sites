---
name: pocketcontext-sites
description: Build, publish, update, roll back, and inspect static websites, Media Library uploads, privacy-first analytics, and contact form submissions in PocketContext Sites via MCP.
---

# PocketContext Sites

PocketContext Sites is a single-owner static website workspace with immutable releases, instant rollbacks, a Media Library, auto-injected first-party analytics (`/_s/m.js`), and built-in contact/lead form endpoints (`POST /_s/forms/{slug}`).

## Golden Workflow

1. **Inspect workspace state first:**
   - Call `sites_read` with `op: "workspace.info"` to learn the live custom domain (`site_url`), active release, configured forms (default `contact`), and unread inbox count.
   - Call `sites_read` with `op: "media.list"` to see photos, PDFs, or brand assets the user already dropped into the Studio Media Library.
2. **Publish atomically in one release (`release.publish`):**
   - Author clean, self-contained HTML/CSS/JS (including Open Graph tags, `<link rel="icon">`, `/robots.txt`, `/sitemap.xml`, and a branded `/404.html`).
   - Always use **trailing-slash-free clean URLs** in internal links (e.g., `/`, `/about`, `/work`, never `/about/`).
   - Bind Media Library uploads directly by `media_id` (e.g., `{"path": "/assets/headshot.jpg", "media_id": "..."}`) — never base64-reupload assets already in Media Library.
   - Include a clear commit `message` (e.g., `"Initial portfolio launch"`).
   - For compiled sites (`dist/`) larger than 2 MiB: zip `dist/`, call `sites_write(op: "upload_link.create", input: {"kind": "zip", "message": "..."})`, upload via `curl -fsS -X PUT --data-binary @dist.zip "<upload_url>"`, and activate via `sites_write(op: "release.activate", input: {"release_id": "..."})`.
3. **Instant single-file edits & rollbacks:**
   - Use `file.patch` (`path`, `target`, `replacement`) or `file.put` for fast surgical updates.
   - Use `release.rollback` (`release_id` or `version`) for instant `< 10 ms` atomic rollbacks.
4. **Contact / lead forms (zero backend code):**
   - A default `contact` form (`POST /_s/forms/contact`) is pre-created at boot.
   - Include a hidden honeypot field `<input type="text" name="_hp" tabindex="-1" autocomplete="off" style="display:none">` and submit via progressive `fetch("/_s/forms/contact", {method: "POST", headers: {"Content-Type": "application/json", "Accept": "application/json"}, body: JSON.stringify({name, email, message, _hp: ""})})` with a graceful fallback to native `<form method="POST" action="/_s/forms/contact">`.
   - Read and triage messages via `sites_read(op: "submissions.list")` and `sites_write(op: "submission.update", input: {"id": "...", "status": "read"})`.
5. **First-party analytics (auto-injected):**
   - Do **not** manually add `<script src="/_s/m.js">` — the server injects it automatically on HTML pages.
   - Optionally call `window.pcsites?.track("cv_download")` on important CTAs.
   - Query live visitors and traffic breakdowns via `sites_read(op: "analytics.summary", input: {"period": "24h"})` or run ad-hoc SQL with `sites_query`.

## Security Boundaries
- Never expose or ask for notification webhook URLs or Resend API keys in chat — those are configured privately in the Studio UI.
- `sites_query` is strictly read-only SQL over the tables returned by `sites_schema`.
