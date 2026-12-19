package sitesruntime

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/pocketcontext-labs/pocketcontext-core/wakewebhook"
)

func recordAuditEvent(app core.App, eventType, actor, reportedAgent, releaseID string, detail map[string]any) {
	col, err := app.FindCachedCollectionByNameOrId("sites_events")
	if err != nil {
		return
	}
	b, _ := json.Marshal(detail)
	rec := core.NewRecord(col)
	rec.Set("event_type", eventType)
	rec.Set("actor", actor)
	rec.Set("reported_agent", truncateStr(reportedAgent, 80))
	rec.Set("release_id", releaseID)
	rec.Set("detail_json", string(b))
	_ = app.Save(rec)
}

func recordToSiteRelease(r *core.Record, activeID string) SiteRelease {
	return SiteRelease{
		ID:              r.Id,
		Version:         r.GetInt("version"),
		Status:          r.GetString("status"),
		Message:         r.GetString("message"),
		FileCount:       r.GetInt("file_count"),
		TotalBytes:      int64(r.GetInt("total_bytes")),
		ManifestSHA256:  r.GetString("manifest_sha256"),
		ParentReleaseID: r.GetString("parent_release_id"),
		Actor:           r.GetString("actor"),
		ReportedAgent:   r.GetString("reported_agent"),
		PublishedAt:     r.GetString("published_at"),
		Created:         r.GetString("created"),
		Active:          r.Id == activeID,
	}
}

func recordToSiteFile(r *core.Record) SiteFile {
	return SiteFile{
		ID:          r.Id,
		ReleaseID:   r.GetString("release_id"),
		Path:        r.GetString("path"),
		SHA256:      r.GetString("sha256"),
		ContentType: r.GetString("content_type"),
		SizeBytes:   int64(r.GetInt("size_bytes")),
		IsHTML:      r.GetBool("is_html"),
	}
}

func recordToSiteMedia(r *core.Record) SiteMedia {
	return SiteMedia{
		ID:            r.Id,
		Filename:      r.GetString("filename"),
		SuggestedPath: r.GetString("suggested_path"),
		SHA256:        r.GetString("sha256"),
		ContentType:   r.GetString("content_type"),
		SizeBytes:     int64(r.GetInt("size_bytes")),
		Width:         r.GetInt("width"),
		Height:        r.GetInt("height"),
		AltText:       r.GetString("alt_text"),
		PreviewURL:    "/api/sites/media/" + r.Id,
		Created:       r.GetString("created"),
	}
}

func recordToSiteRedirect(r *core.Record) SiteRedirect {
	return SiteRedirect{
		ID:          r.Id,
		SourcePath:  r.GetString("source_path"),
		Destination: r.GetString("destination"),
		StatusCode:  r.GetInt("status_code"),
		Enabled:     r.GetBool("enabled"),
		Created:     r.GetString("created"),
		Updated:     r.GetString("updated"),
	}
}

func recordToSiteForm(r *core.Record) SiteForm {
	slug := r.GetString("slug")
	return SiteForm{
		ID:                      r.Id,
		Slug:                    slug,
		Name:                    r.GetString("name"),
		Enabled:                 r.GetBool("enabled"),
		HoneypotField:           r.GetString("honeypot_field"),
		MinSubmitMs:             r.GetInt("min_submit_ms"),
		RequireChallenge:        r.GetBool("require_challenge"),
		BlockedDomains:          parseBlockedDomains(r.GetString("blocked_domains")),
		SuccessRedirect:         r.GetString("success_redirect"),
		WebhookConfigured:       strings.TrimSpace(r.GetString("notify_webhook_url")) != "",
		WebhookSecretConfigured: strings.TrimSpace(r.GetString("notify_webhook_secret")) != "",
		NotifyWebhookFormat:     r.GetString("notify_webhook_format"),
		NotifyEmailTo:           r.GetString("notify_email_to"),
		WebhookLastStatus:       r.GetInt("webhook_last_status"),
		WebhookLastError:        r.GetString("webhook_last_error"),
		WebhookLastDeliveryAt:   r.GetString("webhook_last_delivery_at"),
		EndpointPath:            "/_s/forms/" + slug,
		ChallengePath:           "/_s/forms/" + slug + "/challenge",
		Created:                 r.GetString("created"),
	}
}

func parseBlockedDomains(raw any) []string {
	var parts []string
	switch v := raw.(type) {
	case string:
		for _, line := range strings.FieldsFunc(v, func(r rune) bool {
			return r == ',' || r == '\n' || r == '\r' || r == ';' || r == ' ' || r == '\t'
		}) {
			parts = append(parts, line)
		}
	case []string:
		parts = append(parts, v...)
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok {
				parts = append(parts, s)
			}
		}
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		s := strings.ToLower(strings.TrimSpace(p))
		s = strings.TrimPrefix(s, "https://")
		s = strings.TrimPrefix(s, "http://")
		if !strings.Contains(s, "@") {
			if idx := strings.IndexByte(s, '/'); idx >= 0 {
				s = s[:idx]
			}
			s = strings.TrimPrefix(s, "www.")
			s = strings.TrimPrefix(s, "*.")
			s = strings.TrimPrefix(s, ".")
		}
		s = strings.TrimSpace(s)
		if s == "" || len(s) > 160 || strings.ContainsAny(s, " \t\r\n") {
			continue
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
			if len(out) >= 200 {
				break
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func serializeBlockedDomains(list []string) string {
	return strings.Join(list, "\n")
}

func recordToSiteSubmission(r *core.Record) SiteSubmission {
	payload := map[string]any{}
	if raw := r.GetString("payload_json"); raw != "" {
		_ = json.Unmarshal([]byte(raw), &payload)
	}
	return SiteSubmission{
		ID:          r.Id,
		FormID:      r.GetString("form_id"),
		FormSlug:    r.GetString("form_slug"),
		Status:      r.GetString("status"),
		SenderName:  r.GetString("sender_name"),
		SenderEmail: r.GetString("sender_email"),
		Summary:     r.GetString("summary"),
		Payload:     payload,
		PagePath:    r.GetString("page_path"),
		Country:     r.GetString("country"),
		SpamReason:  r.GetString("spam_reason"),
		Created:     r.GetString("created"),
	}
}

func strArg(in map[string]any, key string) string {
	v, ok := in[key]
	if !ok || v == nil {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return fmt.Sprint(v)
	}
	return strings.TrimSpace(s)
}

func intArg(in map[string]any, key string, fallback int) int {
	v, ok := in[key]
	if !ok || v == nil {
		return fallback
	}
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	default:
		return fallback
	}
}

func boolArg(in map[string]any, key string) (val bool, present bool) {
	v, ok := in[key]
	if !ok || v == nil {
		return false, false
	}
	b, ok := v.(bool)
	return b, ok
}

func handleRead(app core.App, r *http.Request, projectDir, op string, in map[string]any) (any, error) {
	settings := getSettings(app)
	switch op {
	case "workspace.info":
		info := WorkspaceInfo{
			DropAppID:    DropAppID(),
			CustomDomain: CustomDomain(),
			DropDomain:   DropDomain(),
			AppURL:       AppBaseURL(r),
			ManageURL:    ManageURL(),
			SupportURL:   SupportURL(),
			Settings:     settings,
			Forms:        []SiteForm{},
		}
		if info.CustomDomain != "" {
			info.SiteURL = "https://" + info.CustomDomain
		} else if preview := LocalPreviewHost(); preview != "" {
			scheme := "https"
			if preview == "localhost" || preview == "127.0.0.1" {
				scheme = "http"
			}
			info.CustomDomain = preview
			info.SiteURL = scheme + "://" + preview
			info.AppURL = info.SiteURL + "/_/"
		}
		if settings.ActiveReleaseID != "" {
			if rec, err := app.FindRecordById("site_releases", settings.ActiveReleaseID); err == nil {
				rel := recordToSiteRelease(rec, settings.ActiveReleaseID)
				info.ActiveRelease = &rel
			}
		}
		info.PublicStatus, info.PublicServingNotice = workspacePublicStatus(info.CustomDomain, info.DropDomain, info.DropAppID, info.ManageURL, info.ActiveRelease != nil)
		if recs, err := app.FindRecordsByFilter("site_releases", "", "", 500, 0); err == nil {
			info.ReleaseCount = len(recs)
		}
		if recs, err := app.FindRecordsByFilter("site_media", "archived_at = ''", "", 1000, 0); err == nil {
			info.MediaCount = len(recs)
		}
		if recs, err := app.FindRecordsByFilter("site_redirects", "", "", 500, 0); err == nil {
			info.RedirectCount = len(recs)
		}
		if recs, err := app.FindRecordsByFilter("site_forms", "", "created", 100, 0); err == nil {
			for _, f := range recs {
				sf := recordToSiteForm(f)
				var cnt, unread int
				_ = app.DB().NewQuery("SELECT count(*) FROM site_submissions WHERE form_id = {:id} AND status != 'spam'").Bind(dbx.Params{"id": f.Id}).Row(&cnt)
				_ = app.DB().NewQuery("SELECT count(*) FROM site_submissions WHERE form_id = {:id} AND status = 'unread'").Bind(dbx.Params{"id": f.Id}).Row(&unread)
				sf.SubmissionsCount = cnt
				sf.UnreadCount = unread
				info.Forms = append(info.Forms, sf)
			}
		}
		_ = app.DB().NewQuery("SELECT count(*) FROM site_submissions WHERE status = 'unread'").Row(&info.UnreadSubmissions)
		_ = app.DB().NewQuery("SELECT count(*) FROM site_submissions WHERE status != 'spam'").Row(&info.TotalSubmissions)
		_ = app.DB().NewQuery("SELECT count(*), COALESCE(SUM(size_bytes), 0) FROM site_blobs WHERE local_present = 1").Row(&info.LocalBlobCount, &info.LocalBlobBytes)
		if eng := getAnalyticsEngine(app); eng != nil {
			info.LiveVisitors, _ = eng.LiveSnapshot()
		}
		return info, nil

	case "release.list":
		limit := intArg(in, "limit", 50)
		if limit <= 0 || limit > 200 {
			limit = 50
		}
		recs, err := app.FindRecordsByFilter("site_releases", "", "-version", limit, 0)
		if err != nil {
			return nil, err
		}
		items := make([]SiteRelease, 0, len(recs))
		for _, rec := range recs {
			items = append(items, recordToSiteRelease(rec, settings.ActiveReleaseID))
		}
		return map[string]any{"items": items, "active_release_id": settings.ActiveReleaseID}, nil

	case "release.get":
		relRec, err := findReleaseTarget(app, in, settings.ActiveReleaseID)
		if err != nil {
			return nil, err
		}
		files, err := app.FindRecordsByFilter("site_files", "release_id = {:r}", "path", MaxReleaseFiles, 0, dbx.Params{"r": relRec.Id})
		if err != nil {
			return nil, err
		}
		outFiles := make([]SiteFile, 0, len(files))
		for _, f := range files {
			outFiles = append(outFiles, recordToSiteFile(f))
		}
		return map[string]any{
			"release": recordToSiteRelease(relRec, settings.ActiveReleaseID),
			"files":   outFiles,
		}, nil

	case "file.get":
		relRec, err := findReleaseTarget(app, in, settings.ActiveReleaseID)
		if err != nil {
			return nil, err
		}
		normPath, err := NormalizeSitePath(strArg(in, "path"))
		if err != nil {
			return nil, err
		}
		fRec, err := app.FindFirstRecordByFilter("site_files", "release_id = {:r} && path = {:p}", dbx.Params{"r": relRec.Id, "p": normPath})
		if err != nil {
			return nil, notFound("File not found in release.")
		}
		data, err := loadBlob(r.Context(), app, projectDir, fRec.GetString("sha256"))
		if err != nil {
			return nil, err
		}
		ct := fRec.GetString("content_type")
		if len(data) > 512<<10 {
			return nil, badRequest("File exceeds 512 KiB inline read limit; inspect metadata or download via blob URL.")
		}
		resp := map[string]any{
			"file": recordToSiteFile(fRec),
		}
		if isTextContentType(ct) {
			resp["encoding"] = "utf8"
			resp["content"] = string(data)
		} else {
			resp["encoding"] = "base64"
			resp["content"] = base64.StdEncoding.EncodeToString(data)
		}
		return resp, nil

	case "media.list":
		includeArchived, _ := boolArg(in, "include_archived")
		filter := "archived_at = ''"
		if includeArchived {
			filter = ""
		}
		recs, err := app.FindRecordsByFilter("site_media", filter, "-created", 200, 0)
		if err != nil {
			return nil, err
		}
		items := make([]SiteMedia, 0, len(recs))
		for _, rec := range recs {
			items = append(items, recordToSiteMedia(rec))
		}
		return map[string]any{"items": items}, nil

	case "redirects.list":
		recs, err := app.FindRecordsByFilter("site_redirects", "", "source_path", 500, 0)
		if err != nil {
			return nil, err
		}
		items := make([]SiteRedirect, 0, len(recs))
		for _, rec := range recs {
			items = append(items, recordToSiteRedirect(rec))
		}
		return map[string]any{"items": items}, nil

	case "analytics.summary":
		eng := getAnalyticsEngine(app)
		if eng == nil {
			return nil, badRequest("Analytics engine unavailable.")
		}
		return eng.Summary(
			strArg(in, "period"),
			strArg(in, "path"),
			strArg(in, "country"),
			strArg(in, "referrer"),
		), nil

	case "forms.list":
		recs, err := app.FindRecordsByFilter("site_forms", "", "created", 100, 0)
		if err != nil {
			return nil, err
		}
		items := make([]SiteForm, 0, len(recs))
		for _, rec := range recs {
			sf := recordToSiteForm(rec)
			var cnt, unread int
			_ = app.DB().NewQuery("SELECT count(*) FROM site_submissions WHERE form_id = {:id} AND status != 'spam'").Bind(dbx.Params{"id": rec.Id}).Row(&cnt)
			_ = app.DB().NewQuery("SELECT count(*) FROM site_submissions WHERE form_id = {:id} AND status = 'unread'").Bind(dbx.Params{"id": rec.Id}).Row(&unread)
			sf.SubmissionsCount = cnt
			sf.UnreadCount = unread
			items = append(items, sf)
		}
		return map[string]any{"items": items}, nil

	case "submissions.list":
		formSlug := strArg(in, "form_slug")
		status := strArg(in, "status")
		limit := intArg(in, "limit", 50)
		offset := intArg(in, "offset", 0)
		if limit <= 0 || limit > 200 {
			limit = 50
		}
		if offset < 0 {
			offset = 0
		}
		clauses := []string{}
		params := dbx.Params{}
		if formSlug != "" {
			clauses = append(clauses, "form_slug = {:slug}")
			params["slug"] = formSlug
		}
		switch status {
		case "inbox":
			// Active inbox shows unread + read messages (excludes archived and spam).
			clauses = append(clauses, "status != 'spam' && status != 'archived'")
		case "", "all_mail":
			// All Mail / default view hides spam while showing active + archived messages.
			clauses = append(clauses, "status != 'spam'")
		case "all":
			// Explicit "all" returns every submission including spam.
		default:
			clauses = append(clauses, "status = {:st}")
			params["st"] = status
		}
		filter := strings.Join(clauses, " && ")
		recs, err := app.FindRecordsByFilter("site_submissions", filter, "-created", limit, offset, params)
		if err != nil {
			return nil, err
		}
		items := make([]SiteSubmission, 0, len(recs))
		for _, rec := range recs {
			items = append(items, recordToSiteSubmission(rec))
		}
		var unread int
		_ = app.DB().NewQuery("SELECT count(*) FROM site_submissions WHERE status = 'unread'").Row(&unread)
		return map[string]any{"items": items, "unread_count": unread}, nil

	case "submissions.get":
		id := strArg(in, "id")
		if id == "" {
			return nil, badRequest("Submission id is required.")
		}
		rec, err := app.FindRecordById("site_submissions", id)
		if err != nil {
			return nil, notFound("Submission not found.")
		}
		return recordToSiteSubmission(rec), nil

	case "events.list":
		limit := intArg(in, "limit", 50)
		if limit <= 0 || limit > 200 {
			limit = 50
		}
		recs, err := app.FindRecordsByFilter("sites_events", "", "-created", limit, 0)
		if err != nil {
			return nil, err
		}
		items := make([]map[string]any, 0, len(recs))
		for _, rec := range recs {
			var detail map[string]any
			_ = json.Unmarshal([]byte(rec.GetString("detail_json")), &detail)
			items = append(items, map[string]any{
				"id":             rec.Id,
				"event_type":     rec.GetString("event_type"),
				"actor":          rec.GetString("actor"),
				"reported_agent": rec.GetString("reported_agent"),
				"release_id":     rec.GetString("release_id"),
				"detail":         detail,
				"created":        rec.GetString("created"),
			})
		}
		return map[string]any{"items": items}, nil

	case "wake_webhook.get":
		d := wakewebhook.FromApp(app)
		if d == nil {
			return nil, badRequest("Wake webhook dispatcher unavailable.")
		}
		return d.Status(), nil

	default:
		return nil, badRequest(fmt.Sprintf("Unknown read op %q.", op))
	}
}

func findReleaseTarget(app core.App, in map[string]any, activeID string) (*core.Record, error) {
	if id := strArg(in, "release_id"); id != "" {
		rec, err := app.FindRecordById("site_releases", id)
		if err != nil {
			return nil, notFound("Release not found.")
		}
		return rec, nil
	}
	if ver := intArg(in, "version", 0); ver > 0 {
		rec, err := app.FindFirstRecordByFilter("site_releases", "version = {:v}", dbx.Params{"v": ver})
		if err != nil {
			return nil, notFound("Release version not found.")
		}
		return rec, nil
	}
	if activeID != "" {
		rec, err := app.FindRecordById("site_releases", activeID)
		if err == nil {
			return rec, nil
		}
	}
	return nil, notFound("No active release published yet.")
}

func handleWrite(app core.App, r *http.Request, projectDir, op string, in map[string]any, actor, reportedAgent, idemKey string) (any, error) {
	// Idempotency replay (except one-time secret upload_link.create).
	if idemKey != "" && op != "upload_link.create" {
		if rec, err := app.FindFirstRecordByData("sites_idempotency", "key", idemKey); err == nil {
			if rec.GetString("op") != op {
				return nil, conflict("Idempotency key already used for a different operation.")
			}
			var cached any
			if json.Unmarshal([]byte(rec.GetString("response_json")), &cached) == nil {
				return cached, nil
			}
		}
	}

	out, err := executeWrite(r.Context(), app, r, projectDir, op, in, actor, reportedAgent)
	if err != nil {
		return nil, err
	}

	if idemKey != "" && op != "upload_link.create" {
		if col, err := app.FindCachedCollectionByNameOrId("sites_idempotency"); err == nil {
			b, _ := json.Marshal(out)
			rec := core.NewRecord(col)
			rec.Set("key", idemKey)
			rec.Set("op", op)
			rec.Set("response_json", string(b))
			rec.Set("expires_at", time.Now().UTC().Add(24*time.Hour).Format(time.RFC3339))
			_ = app.Save(rec)
		}
	}
	return out, nil
}

type manifestEntry struct {
	Path        string
	SHA256      string
	ContentType string
	SizeBytes   int64
	IsHTML      bool
	Excerpt     string
}

func nextReleaseVersion(app core.App) int {
	var maxVer int
	_ = app.DB().NewQuery("SELECT COALESCE(MAX(version), 0) FROM site_releases").Row(&maxVer)
	return maxVer + 1
}

func executeWrite(ctx context.Context, app core.App, r *http.Request, projectDir, op string, in map[string]any, actor, reportedAgent string) (any, error) {
	settings := getSettings(app)

	switch op {
	case "release.publish":
		return opReleasePublish(ctx, app, projectDir, in, settings, actor, reportedAgent)

	case "file.put":
		pathStr := strArg(in, "path")
		if pathStr == "" {
			return nil, badRequest("path is required.")
		}
		fileObj := map[string]any{"path": pathStr}
		for _, k := range []string{"content", "encoding", "sha256", "media_id", "content_type"} {
			if v, ok := in[k]; ok {
				fileObj[k] = v
			}
		}
		msg := strArg(in, "message")
		if msg == "" {
			msg = "Update " + pathStr
		}
		pubIn := map[string]any{
			"files":    []any{fileObj},
			"message":  msg,
			"activate": true,
		}
		return opReleasePublish(ctx, app, projectDir, pubIn, settings, actor, reportedAgent)

	case "file.patch":
		normPath, err := NormalizeSitePath(strArg(in, "path"))
		if err != nil {
			return nil, err
		}
		if settings.ActiveReleaseID == "" {
			return nil, badRequest("No active release to patch.")
		}
		fRec, err := app.FindFirstRecordByFilter("site_files", "release_id = {:r} && path = {:p}", dbx.Params{"r": settings.ActiveReleaseID, "p": normPath})
		if err != nil {
			return nil, notFound("File not found in active release.")
		}
		data, err := loadBlob(ctx, app, projectDir, fRec.GetString("sha256"))
		if err != nil {
			return nil, err
		}
		target, ok := in["target"].(string)
		if !ok || target == "" {
			return nil, badRequest("target string is required for file.patch.")
		}
		replacement, ok := in["replacement"].(string)
		if !ok {
			return nil, badRequest("replacement string is required for file.patch.")
		}
		src := string(data)
		if !strings.Contains(src, target) {
			return nil, conflict("target text was not found in " + normPath)
		}
		replaceAll, _ := boolArg(in, "replace_all")
		var updated string
		if replaceAll {
			updated = strings.ReplaceAll(src, target, replacement)
		} else {
			updated = strings.Replace(src, target, replacement, 1)
		}
		msg := strArg(in, "message")
		if msg == "" {
			msg = "Patch " + normPath
		}
		return opReleasePublish(ctx, app, projectDir, map[string]any{
			"files": []any{map[string]any{
				"path":     normPath,
				"content":  updated,
				"encoding": "utf8",
			}},
			"message":  msg,
			"activate": true,
		}, settings, actor, reportedAgent)

	case "release.create_draft":
		col, err := app.FindCachedCollectionByNameOrId("site_releases")
		if err != nil {
			return nil, err
		}
		ver := nextReleaseVersion(app)
		rec := core.NewRecord(col)
		rec.Set("version", ver)
		rec.Set("status", "draft")
		rec.Set("message", truncateStr(strArg(in, "message"), 200))
		rec.Set("file_count", 0)
		rec.Set("total_bytes", 0)
		rec.Set("manifest_sha256", "")
		rec.Set("parent_release_id", settings.ActiveReleaseID)
		rec.Set("actor", actor)
		rec.Set("reported_agent", reportedAgent)
		if err := app.Save(rec); err != nil {
			return nil, err
		}
		recordAuditEvent(app, "release.create_draft", actor, reportedAgent, rec.Id, map[string]any{"version": ver})
		return recordToSiteRelease(rec, settings.ActiveReleaseID), nil

	case "upload_link.create":
		kind := strArg(in, "kind")
		if kind == "" {
			kind = "zip"
		}
		if kind != "zip" && kind != "blob" {
			return nil, badRequest("kind must be 'zip' or 'blob'.")
		}
		releaseID := strArg(in, "release_id")
		if kind == "zip" {
			if releaseID == "" {
				// Auto-create a draft release for convenience!
				col, err := app.FindCachedCollectionByNameOrId("site_releases")
				if err != nil {
					return nil, err
				}
				ver := nextReleaseVersion(app)
				drec := core.NewRecord(col)
				drec.Set("version", ver)
				drec.Set("status", "draft")
				drec.Set("message", truncateStr(strArg(in, "message"), 200))
				drec.Set("parent_release_id", settings.ActiveReleaseID)
				drec.Set("actor", actor)
				drec.Set("reported_agent", reportedAgent)
				if err := app.Save(drec); err != nil {
					return nil, err
				}
				releaseID = drec.Id
			} else {
				relRec, err := app.FindRecordById("site_releases", releaseID)
				if err != nil || relRec.GetString("status") != "draft" {
					return nil, badRequest("release_id must refer to an existing draft release.")
				}
			}
		}
		expectedSHA := strings.ToLower(strArg(in, "expected_sha256"))
		if expectedSHA != "" && !sha256Pattern.MatchString(expectedSHA) {
			return nil, badRequest("expected_sha256 must be a 64-char lowercase hex SHA-256.")
		}
		token, err := randomToken32()
		if err != nil {
			return nil, err
		}
		expiresAt := time.Now().UTC().Add(15 * time.Minute).Format(time.RFC3339)
		col, err := app.FindCachedCollectionByNameOrId("site_upload_links")
		if err != nil {
			return nil, err
		}
		linkRec := core.NewRecord(col)
		linkRec.Set("token_hash", hashToken(token))
		linkRec.Set("kind", kind)
		linkRec.Set("release_id", releaseID)
		linkRec.Set("expected_sha256", expectedSHA)
		linkRec.Set("max_bytes", MaxUploadLinkBytes)
		linkRec.Set("expires_at", expiresAt)
		linkRec.Set("used_at", "")
		if err := app.Save(linkRec); err != nil {
			return nil, err
		}
		uploadURL := AppBaseURL(r) + "/api/sites/upload/" + token
		return map[string]any{
			"upload_url": uploadURL,
			"method":     "PUT",
			"kind":       kind,
			"release_id": releaseID,
			"max_bytes":  MaxUploadLinkBytes,
			"expires_at": expiresAt,
		}, nil

	case "release.activate", "release.rollback":
		relRec, err := findReleaseTarget(app, in, "")
		if err != nil {
			return nil, err
		}
		if relRec.GetInt("file_count") <= 0 {
			return nil, badRequest("Cannot activate an empty release.")
		}
		now := utcNowRFC3339()
		if err := app.RunInTransaction(func(tx core.App) error {
			if relRec.GetString("status") != "published" {
				relRec.Set("status", "published")
				relRec.Set("published_at", now)
				if err := tx.Save(relRec); err != nil {
					return err
				}
			}
			sRec, err := getSettingsRecord(tx)
			if err != nil {
				return err
			}
			sRec.Set("active_release_id", relRec.Id)
			sRec.Set("revision", sRec.GetInt("revision")+1)
			return tx.Save(sRec)
		}); err != nil {
			return nil, err
		}
		recordAuditEvent(app, op, actor, reportedAgent, relRec.Id, map[string]any{
			"version":             relRec.GetInt("version"),
			"previous_release_id": settings.ActiveReleaseID,
		})
		go maybeEvictInactiveBlobs(app, projectDir)
		out := map[string]any{
			"ok":      true,
			"release": recordToSiteRelease(relRec, relRec.Id),
		}
		attachReleaseDeliveryInfo(out, true, relRec.GetInt("version"))
		return out, nil

	case "media.update":
		id := strArg(in, "id")
		if id == "" {
			return nil, badRequest("media id is required.")
		}
		rec, err := app.FindRecordById("site_media", id)
		if err != nil {
			return nil, notFound("Media not found.")
		}
		if sp := strArg(in, "suggested_path"); sp != "" {
			norm, err := NormalizeSitePath(sp)
			if err != nil {
				return nil, err
			}
			rec.Set("suggested_path", norm)
		}
		if _, ok := in["alt_text"]; ok {
			rec.Set("alt_text", truncateStr(strArg(in, "alt_text"), 500))
		}
		if err := app.Save(rec); err != nil {
			return nil, err
		}
		return recordToSiteMedia(rec), nil

	case "media.archive":
		id := strArg(in, "id")
		if id == "" {
			return nil, badRequest("media id is required.")
		}
		rec, err := app.FindRecordById("site_media", id)
		if err != nil {
			return nil, notFound("Media not found.")
		}
		rec.Set("archived_at", utcNowRFC3339())
		if err := app.Save(rec); err != nil {
			return nil, err
		}
		recordAuditEvent(app, "media.archive", actor, reportedAgent, "", map[string]any{"media_id": id})
		return map[string]any{"ok": true, "id": id}, nil

	case "redirect.upsert":
		src := strings.TrimSpace(strArg(in, "source_path"))
		dest := strings.TrimSpace(strArg(in, "destination"))
		if src == "" || !strings.HasPrefix(src, "/") || strings.ContainsAny(src, "\\\r\n") {
			return nil, badRequest("source_path must start with '/' (e.g., '/cv' or '/old/*').")
		}
		if dest == "" || (!strings.HasPrefix(dest, "/") && !strings.HasPrefix(dest, "https://") && !strings.HasPrefix(dest, "http://")) {
			return nil, badRequest("destination must be a relative path ('/assets/cv.pdf') or http(s):// URL.")
		}
		if strings.HasPrefix(dest, "http://") || strings.HasPrefix(dest, "https://") {
			if _, err := url.ParseRequestURI(dest); err != nil {
				return nil, badRequest("Invalid destination URL.")
			}
		}
		code := intArg(in, "status_code", http.StatusMovedPermanently)
		if code != http.StatusMovedPermanently && code != http.StatusFound {
			return nil, badRequest("status_code must be 301 or 302.")
		}
		enabled := true
		if b, ok := boolArg(in, "enabled"); ok {
			enabled = b
		}
		rec, err := app.FindFirstRecordByData("site_redirects", "source_path", src)
		if err != nil {
			col, cErr := app.FindCachedCollectionByNameOrId("site_redirects")
			if cErr != nil {
				return nil, cErr
			}
			rec = core.NewRecord(col)
			rec.Set("source_path", src)
		}
		rec.Set("destination", dest)
		rec.Set("status_code", code)
		rec.Set("enabled", enabled)
		if err := app.Save(rec); err != nil {
			return nil, err
		}
		recordAuditEvent(app, "redirect.upsert", actor, reportedAgent, "", map[string]any{"source_path": src, "destination": dest, "status_code": code})
		return recordToSiteRedirect(rec), nil

	case "redirect.delete":
		var rec *core.Record
		var err error
		if id := strArg(in, "id"); id != "" {
			rec, err = app.FindRecordById("site_redirects", id)
		} else if src := strArg(in, "source_path"); src != "" {
			rec, err = app.FindFirstRecordByData("site_redirects", "source_path", src)
		} else {
			return nil, badRequest("id or source_path is required.")
		}
		if err != nil {
			return nil, notFound("Redirect not found.")
		}
		if err := app.Delete(rec); err != nil {
			return nil, err
		}
		recordAuditEvent(app, "redirect.delete", actor, reportedAgent, "", map[string]any{"source_path": rec.GetString("source_path")})
		return map[string]any{"ok": true, "id": rec.Id}, nil

	case "form.create":
		slug := strings.ToLower(strArg(in, "slug"))
		if !formSlugPattern.MatchString(slug) || len(slug) < 2 || len(slug) > 48 {
			return nil, badRequest("slug must be 2–48 lowercase letters, digits, or hyphens.")
		}
		if _, err := app.FindFirstRecordByData("site_forms", "slug", slug); err == nil {
			return nil, conflict("A form with this slug already exists.")
		}
		name := strArg(in, "name")
		if name == "" {
			name = strings.ToUpper(slug[:1]) + slug[1:]
		}
		col, err := app.FindCachedCollectionByNameOrId("site_forms")
		if err != nil {
			return nil, err
		}
		rec := core.NewRecord(col)
		rec.Set("slug", slug)
		rec.Set("name", truncateStr(name, 80))
		rec.Set("enabled", true)
		hp := strArg(in, "honeypot_field")
		if hp == "" {
			hp = "_hp"
		}
		rec.Set("honeypot_field", truncateStr(hp, 40))
		rec.Set("min_submit_ms", intArg(in, "min_submit_ms", 1500))
		reqChallenge := true
		if b, ok := boolArg(in, "require_challenge"); ok {
			reqChallenge = b
		}
		rec.Set("require_challenge", reqChallenge)
		if rawBlocked, ok := in["blocked_domains"]; ok {
			rec.Set("blocked_domains", serializeBlockedDomains(parseBlockedDomains(rawBlocked)))
		}
		if redir := strArg(in, "success_redirect"); redir != "" {
			if !validRelativeRedirect(redir) {
				return nil, badRequest("success_redirect must be a relative path like '/thanks'.")
			}
			rec.Set("success_redirect", redir)
		}
		rec.Set("notify_webhook_format", "auto")
		if err := app.Save(rec); err != nil {
			return nil, err
		}
		recordAuditEvent(app, "form.create", actor, reportedAgent, "", map[string]any{"slug": slug})
		return recordToSiteForm(rec), nil

	case "form.update":
		var rec *core.Record
		var err error
		if id := strArg(in, "id"); id != "" {
			rec, err = app.FindRecordById("site_forms", id)
		} else if slug := strArg(in, "slug"); slug != "" {
			rec, err = app.FindFirstRecordByData("site_forms", "slug", slug)
		} else {
			return nil, badRequest("form id or slug is required.")
		}
		if err != nil {
			return nil, notFound("Form not found.")
		}
		if name := strArg(in, "name"); name != "" {
			rec.Set("name", truncateStr(name, 80))
		}
		if b, ok := boolArg(in, "enabled"); ok {
			rec.Set("enabled", b)
		}
		if hp := strArg(in, "honeypot_field"); hp != "" {
			rec.Set("honeypot_field", truncateStr(hp, 40))
		}
		if _, ok := in["min_submit_ms"]; ok {
			ms := intArg(in, "min_submit_ms", 1500)
			if ms < 0 || ms > 60000 {
				return nil, badRequest("min_submit_ms must be 0–60000.")
			}
			rec.Set("min_submit_ms", ms)
		}
		if b, ok := boolArg(in, "require_challenge"); ok {
			rec.Set("require_challenge", b)
		}
		if rawBlocked, ok := in["blocked_domains"]; ok {
			rec.Set("blocked_domains", serializeBlockedDomains(parseBlockedDomains(rawBlocked)))
		}
		if _, ok := in["success_redirect"]; ok {
			redir := strArg(in, "success_redirect")
			if redir != "" && !validRelativeRedirect(redir) {
				return nil, badRequest("success_redirect must be a relative path like '/thanks'.")
			}
			rec.Set("success_redirect", redir)
		}
		// Notification credentials are write-only (stored Hidden, never returned by reads/SQL/backups)
		// and configurable with full UI / API / MCP parity for the owner role.
		if _, hasWH := in["notify_webhook_url"]; hasWH {
			wh := strArg(in, "notify_webhook_url")
			if wh != "" {
				if err := validatePublicWebhookURL(wh); err != nil {
					return nil, badRequest(err.Error())
				}
			} else {
				rec.Set("webhook_last_status", 0)
				rec.Set("webhook_last_error", "")
				rec.Set("webhook_last_delivery_at", "")
			}
			rec.Set("notify_webhook_url", wh)
		}
		if _, hasSecret := in["notify_webhook_secret"]; hasSecret {
			sec := strArg(in, "notify_webhook_secret")
			if sec != "" {
				if err := validateWebhookSecret(sec); err != nil {
					return nil, badRequest(err.Error())
				}
			}
			rec.Set("notify_webhook_secret", sec)
		}
		if fmtVal := strArg(in, "notify_webhook_format"); fmtVal != "" {
			switch fmtVal {
			case "auto", "generic", "slack", "discord", "telegram", "ntfy":
				rec.Set("notify_webhook_format", fmtVal)
			default:
				return nil, badRequest("Unsupported notify_webhook_format.")
			}
		}
		if _, hasEmail := in["notify_email_to"]; hasEmail {
			rec.Set("notify_email_to", truncateStr(strArg(in, "notify_email_to"), 160))
		}
		if err := app.Save(rec); err != nil {
			return nil, err
		}
		recordAuditEvent(app, "form.update", actor, reportedAgent, "", map[string]any{"slug": rec.GetString("slug")})
		return recordToSiteForm(rec), nil

	case "form.test_alert":
		slug := strArg(in, "slug")
		if slug == "" {
			slug = "contact"
		}
		rec, err := app.FindFirstRecordByData("site_forms", "slug", slug)
		if err != nil {
			return nil, notFound("Form not found.")
		}
		testSub := SiteSubmission{
			ID:          "test",
			FormID:      rec.Id,
			FormSlug:    slug,
			Status:      "unread",
			SenderName:  "Ada Lovelace",
			SenderEmail: "ada@example.com",
			Summary:     "This is a test notification from your PocketContext Sites app.",
			Payload: map[string]any{
				"name":       "Ada Lovelace",
				"email":      "ada@example.com",
				"company":    "Analytical Engines",
				"seat_count": 25,
				"message":    "This is a test notification from your PocketContext Sites app.",
			},
			PagePath: "/",
			Created:  utcNowRFC3339(),
		}
		siteDomain := CustomDomain()
		if siteDomain == "" {
			siteDomain = AppBaseURL(r)
		}
		sent := []string{}
		if wh := strings.TrimSpace(rec.GetString("notify_webhook_url")); wh != "" {
			sec := strings.TrimSpace(rec.GetString("notify_webhook_secret"))
			status, err := sendFormWebhook(wh, rec.GetString("notify_webhook_format"), sec, siteDomain, testSub, true)
			recordFormWebhookTelemetry(app, rec.Id, status, sanitizeWebhookError(err, wh, sec))
			if err != nil {
				return nil, badRequest("Webhook test failed: " + sanitizeWebhookError(err, wh, sec))
			}
			sent = append(sent, "webhook")
		}
		if emailTo := strings.TrimSpace(rec.GetString("notify_email_to")); emailTo != "" {
			key, from := getResendConfig(app)
			if key == "" {
				return nil, badRequest("Configure a Resend API key in Settings before testing email alerts.")
			}
			if err := sendFormResendEmail(key, from, emailTo, siteDomain, testSub); err != nil {
				return nil, badRequest("Resend email test failed: " + err.Error())
			}
			sent = append(sent, "email")
		}
		if len(sent) == 0 {
			return nil, badRequest("No webhook URL or email recipient is configured on this form.")
		}
		return map[string]any{"ok": true, "sent": sent}, nil

	case "submission.update":
		id := strArg(in, "id")
		status := strArg(in, "status")
		if id == "" {
			return nil, badRequest("submission id is required.")
		}
		switch status {
		case "unread", "read", "archived", "spam":
		default:
			return nil, badRequest("status must be unread, read, archived, or spam.")
		}
		rec, err := app.FindRecordById("site_submissions", id)
		if err != nil {
			return nil, notFound("Submission not found.")
		}
		rec.Set("status", status)
		if status == "spam" && rec.GetString("spam_reason") == "" {
			rec.Set("spam_reason", "manual")
		}
		if err := app.Save(rec); err != nil {
			return nil, err
		}
		recordAuditEvent(app, "submission.update", actor, reportedAgent, "", map[string]any{"id": id, "status": status})
		return recordToSiteSubmission(rec), nil

	case "settings.update":
		rec, err := getSettingsRecord(app)
		if err != nil {
			return nil, err
		}
		if b, ok := boolArg(in, "analytics_enabled"); ok {
			rec.Set("analytics_enabled", b)
		}
		if b, ok := boolArg(in, "analytics_inject_script"); ok {
			rec.Set("analytics_inject_script", b)
		}
		if b, ok := boolArg(in, "clean_urls"); ok {
			rec.Set("clean_urls", b)
		}
		if _, ok := in["analytics_retention_days"]; ok {
			days := intArg(in, "analytics_retention_days", DefaultRetentionDays)
			if days < 1 || days > 365 {
				return nil, badRequest("analytics_retention_days must be between 1 and 365.")
			}
			rec.Set("analytics_retention_days", days)
		}
		if _, ok := in["resend_api_key"]; ok {
			rec.Set("resend_api_key", strArg(in, "resend_api_key"))
		}
		if _, ok := in["resend_from_email"]; ok {
			rec.Set("resend_from_email", truncateStr(strArg(in, "resend_from_email"), 160))
		}
		if rawExc, ok := in["mcp_redirect_exceptions"]; ok {
			if actor != "owner" {
				return nil, forbidden("MCP redirect exceptions can only be modified by the owner.")
			}
			list := []string{}
			if arr, ok := rawExc.([]any); ok {
				for _, item := range arr {
					if s, ok := item.(string); ok {
						list = append(list, s)
					}
				}
			}
			clean, err := validateRedirectExceptions(list)
			if err != nil {
				return nil, err
			}
			b, _ := json.Marshal(clean)
			rec.Set("mcp_redirect_exceptions", string(b))
		}
		rec.Set("revision", rec.GetInt("revision")+1)
		if err := app.Save(rec); err != nil {
			return nil, err
		}
		recordAuditEvent(app, "settings.update", actor, reportedAgent, "", map[string]any{"revision": rec.GetInt("revision")})
		return getSettings(app), nil

	case "wake_webhook.update":
		d := wakewebhook.FromApp(app)
		if d == nil {
			return nil, badRequest("Wake webhook dispatcher unavailable.")
		}
		var upd wakewebhook.UpdateInput
		if b, ok := boolArg(in, "enabled"); ok {
			upd.Enabled = &b
		}
		if _, ok := in["url"]; ok {
			u := strArg(in, "url")
			upd.URL = &u
		}
		if _, ok := in["secret"]; ok {
			s := strArg(in, "secret")
			upd.Secret = &s
		}
		if rawTopics, ok := in["topics"]; ok {
			topics := []string{}
			if arr, ok := rawTopics.([]any); ok {
				for _, item := range arr {
					if s, ok := item.(string); ok {
						topics = append(topics, s)
					}
				}
			}
			upd.Topics = &topics
		}
		if b, ok := boolArg(in, "clear"); ok {
			upd.Clear = b
		}
		status, err := d.Update(upd)
		if err != nil {
			return nil, badRequest(err.Error())
		}
		recordAuditEvent(app, "wake_webhook.update", actor, reportedAgent, "", map[string]any{
			"enabled":        status.Enabled,
			"url_configured": status.URLConfigured,
			"clear":          upd.Clear,
		})
		return status, nil

	case "wake_webhook.test":
		d := wakewebhook.FromApp(app)
		if d == nil {
			return nil, badRequest("Wake webhook dispatcher unavailable.")
		}
		res, err := d.Test(r.Context(), strArg(in, "topic_id"))
		if err != nil {
			return nil, badRequest(err.Error())
		}
		recordAuditEvent(app, "wake_webhook.test", actor, reportedAgent, "", map[string]any{
			"ok":          res.OK,
			"status_code": res.StatusCode,
		})
		return res, nil

	default:
		return nil, badRequest(fmt.Sprintf("Unknown write op %q.", op))
	}
}

func opReleasePublish(ctx context.Context, app core.App, projectDir string, in map[string]any, settings SiteSettings, actor, reportedAgent string) (any, error) {
	baseID := strArg(in, "base_release_id")
	if baseID == "" {
		baseID = settings.ActiveReleaseID
	}
	manifest := map[string]manifestEntry{}
	parentID := ""
	if baseID != "" && baseID != "empty" {
		if _, err := app.FindRecordById("site_releases", baseID); err != nil {
			return nil, notFound("base_release_id not found.")
		}
		parentID = baseID
		existing, err := app.FindRecordsByFilter("site_files", "release_id = {:r}", "", MaxReleaseFiles, 0, dbx.Params{"r": baseID})
		if err != nil {
			return nil, err
		}
		for _, f := range existing {
			manifest[f.GetString("path")] = manifestEntry{
				Path:        f.GetString("path"),
				SHA256:      f.GetString("sha256"),
				ContentType: f.GetString("content_type"),
				SizeBytes:   int64(f.GetInt("size_bytes")),
				IsHTML:      f.GetBool("is_html"),
				Excerpt:     f.GetString("text_excerpt"),
			}
		}
	}

	// Apply delete_paths first.
	if rawDel, ok := in["delete_paths"].([]any); ok {
		for _, item := range rawDel {
			if s, ok := item.(string); ok {
				if norm, err := NormalizeSitePath(s); err == nil {
					delete(manifest, norm)
				}
			}
		}
	}

	// Apply added/updated files.
	rawFiles, _ := in["files"].([]any)
	var inlineBytes int64
	for _, item := range rawFiles {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, badRequest("Each entry in files must be an object.")
		}
		normPath, err := NormalizeSitePath(strArg(m, "path"))
		if err != nil {
			return nil, err
		}
		mediaID := strArg(m, "media_id")
		shaRef := strings.ToLower(strArg(m, "sha256"))
		contentRaw, hasContent := m["content"].(string)

		switch {
		case mediaID != "":
			mRec, err := app.FindRecordById("site_media", mediaID)
			if err != nil {
				return nil, notFound("media_id not found: " + mediaID)
			}
			ct := strArg(m, "content_type")
			if ct == "" {
				ct = mRec.GetString("content_type")
			}
			manifest[normPath] = manifestEntry{
				Path:        normPath,
				SHA256:      mRec.GetString("sha256"),
				ContentType: ct,
				SizeBytes:   int64(mRec.GetInt("size_bytes")),
				IsHTML:      isHTMLContentType(ct),
				Excerpt:     mRec.GetString("alt_text"),
			}

		case shaRef != "":
			if !sha256Pattern.MatchString(shaRef) {
				return nil, badRequest("Invalid sha256 reference for " + normPath)
			}
			bRec, err := app.FindFirstRecordByData("site_blobs", "sha256", shaRef)
			if err != nil {
				return nil, notFound("Referenced blob sha256 not uploaded yet: " + shaRef)
			}
			ct := strArg(m, "content_type")
			if ct == "" {
				ct = DetectContentType(normPath, nil)
			}
			manifest[normPath] = manifestEntry{
				Path:        normPath,
				SHA256:      shaRef,
				ContentType: ct,
				SizeBytes:   int64(bRec.GetInt("size_bytes")),
				IsHTML:      isHTMLContentType(ct),
			}

		case hasContent:
			enc := strings.ToLower(strArg(m, "encoding"))
			var data []byte
			if enc == "base64" {
				decoded, err := base64.StdEncoding.DecodeString(contentRaw)
				if err != nil {
					return nil, badRequest("Invalid base64 content for " + normPath)
				}
				data = decoded
			} else {
				data = []byte(contentRaw)
			}
			inlineBytes += int64(len(data))
			if inlineBytes > MaxInlinePublishBytes {
				return nil, badRequest("Inline files exceed 2 MiB per call; use upload_link.create for larger builds.")
			}
			ct := strArg(m, "content_type")
			if ct == "" {
				ct = DetectContentType(normPath, data)
			}
			shaHex, err := storeBlob(ctx, app, projectDir, ct, data)
			if err != nil {
				return nil, err
			}
			manifest[normPath] = manifestEntry{
				Path:        normPath,
				SHA256:      shaHex,
				ContentType: ct,
				SizeBytes:   int64(len(data)),
				IsHTML:      isHTMLContentType(ct),
				Excerpt:     extractTextExcerpt(normPath, ct, data),
			}

		default:
			return nil, badRequest("Each file entry needs content, media_id, or sha256: " + normPath)
		}
	}

	if len(manifest) == 0 {
		return nil, badRequest("Release must contain at least one file.")
	}
	if len(manifest) > MaxReleaseFiles {
		return nil, badRequest(fmt.Sprintf("Release exceeds maximum %d files.", MaxReleaseFiles))
	}

	entries := make([]manifestEntry, 0, len(manifest))
	var totalBytes int64
	for _, e := range manifest {
		entries = append(entries, e)
		totalBytes += e.SizeBytes
	}
	if totalBytes > MaxReleaseBytes {
		return nil, badRequest(fmt.Sprintf("Release exceeds %d MiB total size limit.", MaxReleaseBytes>>20))
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })

	mh := sha256.New()
	for _, e := range entries {
		fmt.Fprintf(mh, "%s:%s\n", e.Path, e.SHA256)
	}
	manifestSHA := hex.EncodeToString(mh.Sum(nil))

	activate := true
	if b, ok := boolArg(in, "activate"); ok {
		activate = b
	}
	msg := truncateStr(strArg(in, "message"), 200)
	if msg == "" {
		msg = "Publish site"
	}

	var relRec *core.Record
	now := utcNowRFC3339()
	if err := app.RunInTransaction(func(tx core.App) error {
		relCol, err := tx.FindCachedCollectionByNameOrId("site_releases")
		if err != nil {
			return err
		}
		fileCol, err := tx.FindCachedCollectionByNameOrId("site_files")
		if err != nil {
			return err
		}
		ver := nextReleaseVersion(tx)
		relRec = core.NewRecord(relCol)
		relRec.Set("version", ver)
		if activate {
			relRec.Set("status", "published")
			relRec.Set("published_at", now)
		} else {
			relRec.Set("status", "draft")
		}
		relRec.Set("message", msg)
		relRec.Set("file_count", len(entries))
		relRec.Set("total_bytes", totalBytes)
		relRec.Set("manifest_sha256", manifestSHA)
		relRec.Set("parent_release_id", parentID)
		relRec.Set("actor", actor)
		relRec.Set("reported_agent", reportedAgent)
		if err := tx.Save(relRec); err != nil {
			return err
		}
		for _, e := range entries {
			fRec := core.NewRecord(fileCol)
			fRec.Set("release_id", relRec.Id)
			fRec.Set("path", e.Path)
			fRec.Set("sha256", e.SHA256)
			fRec.Set("content_type", e.ContentType)
			fRec.Set("size_bytes", e.SizeBytes)
			fRec.Set("is_html", e.IsHTML)
			fRec.Set("text_excerpt", e.Excerpt)
			if err := tx.Save(fRec); err != nil {
				return err
			}
		}
		if activate {
			sRec, err := getSettingsRecord(tx)
			if err != nil {
				return err
			}
			sRec.Set("active_release_id", relRec.Id)
			sRec.Set("revision", sRec.GetInt("revision")+1)
			if err := tx.Save(sRec); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}

	recordAuditEvent(app, "release.publish", actor, reportedAgent, relRec.Id, map[string]any{
		"version":    relRec.GetInt("version"),
		"file_count": len(entries),
		"message":    msg,
		"activated":  activate,
	})
	if activate {
		go maybeEvictInactiveBlobs(app, projectDir)
	}
	activeID := settings.ActiveReleaseID
	if activate {
		activeID = relRec.Id
	}
	out := map[string]any{
		"ok":      true,
		"release": recordToSiteRelease(relRec, activeID),
	}
	attachReleaseDeliveryInfo(out, activate, relRec.GetInt("version"))
	return out, nil
}

func workspacePublicStatus(customDomain, dropDomain, dropAppID, manageURL string, hasActiveRelease bool) (status, notice string) {
	if customDomain != "" {
		if hasActiveRelease {
			return "live", ""
		}
		return "awaiting_release", ""
	}
	if hasActiveRelease {
		status = "awaiting_custom_domain"
	} else {
		status = "awaiting_release_and_domain"
	}
	originDesc := "the Drop app domain"
	if dropDomain != "" {
		originDesc = dropDomain
	}
	var nextParts []string
	if dropAppID != "" {
		nextParts = append(nextParts, fmt.Sprintf("Drop MCP (drop_read what='credits' and what='custom_domain' app=%q, then drop_write op='custom_domain.set' and 'custom_domain.check')", dropAppID))
	} else {
		nextParts = append(nextParts, "Drop MCP (custom_domain.set)")
	}
	if manageURL != "" {
		nextParts = append(nextParts, manageURL)
	}
	notice = fmt.Sprintf(
		"Public static sites and previews are served exclusively on your custom domain—never on %s, which stays strictly private for the PocketContext Sites app and MCP for domain security and accountability. Build and preview locally first, then attach your custom domain via %s (requires positive Drop credits, no overdraft).",
		originDesc,
		strings.Join(nextParts, " or "),
	)
	return status, notice
}

func attachReleaseDeliveryInfo(out map[string]any, active bool, version int) {
	if !active {
		out["public_status"] = "draft"
		return
	}
	if cd := CustomDomain(); cd != "" {
		out["public_status"] = "live"
		out["live_url"] = "https://" + cd
		return
	}
	dropDomain := DropDomain()
	dropAppID := DropAppID()
	manageURL := ManageURL()
	out["public_status"] = "awaiting_custom_domain"
	if dropAppID != "" {
		out["drop_app_id"] = dropAppID
	}
	if manageURL != "" {
		out["manage_url"] = manageURL
	}
	originDesc := "the Drop app domain"
	if dropDomain != "" {
		originDesc = dropDomain
	}
	action := "attach a custom domain in PocketContext Drop (requires positive Drop credits, no overdraft)"
	if dropAppID != "" {
		action = fmt.Sprintf("attach a custom domain via Drop MCP (drop_read what='credits', drop_write op='custom_domain.set' for app %q, share the returned DNS records, then drop_write op='custom_domain.check') or in Drop Console", dropAppID)
	}
	out["warning"] = fmt.Sprintf(
		"Release v%d is stored and set as active, but it is NOT publicly reachable yet because no custom domain is attached. By design (security and domain accountability), %s only serves the private PocketContext Sites app and MCP—never static site pages or previews. Do not share the Drop app URL as the live site URL. Preview changes locally, then %s.",
		version,
		originDesc,
		action,
	)
}
