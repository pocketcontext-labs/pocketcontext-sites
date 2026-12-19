package sitesruntime

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/pocketcontext-labs/pocketcontext-core/wakestream"
	"github.com/pocketcontext-labs/pocketcontext-core/wakewebhook"
)

var (
	bbcodeLinkRe = regexp.MustCompile(`(?i)\[(?:url|link)(?:=[^\]]*)?\]`)
	rawURLRe     = regexp.MustCompile(`(?i)https?://[^\s"'<>\]\)]+`)
)

func handlePublicFormSubmission(re *core.RequestEvent, slug string, perMinLim, perHourLim *ipLimiter) error {
	re.Response.Header().Set("Cache-Control", "no-store")
	if !formSlugPattern.MatchString(slug) || len(slug) > 48 {
		return re.NotFoundError("Form not found.", nil)
	}
	ip := extractClientIP(re.Request)
	if !perMinLim.allow(ip) || !perHourLim.allow(ip) {
		return re.Error(http.StatusTooManyRequests, "Too many submissions. Please try again shortly.", nil)
	}

	// Enforce same-origin when Origin header is present.
	if origin := strings.TrimSpace(re.Request.Header.Get("Origin")); origin != "" {
		if u, err := url.Parse(origin); err != nil || !strings.EqualFold(u.Host, re.Request.Host) {
			return re.ForbiddenError("Cross-origin form submissions are not allowed.", nil)
		}
	}

	formRec, err := re.App.FindFirstRecordByData("site_forms", "slug", slug)
	if err != nil || !formRec.GetBool("enabled") {
		return re.NotFoundError("Form not found.", nil)
	}

	// Parse JSON or HTML form-urlencoded body with strict 64 KiB cap.
	re.Request.Body = http.MaxBytesReader(re.Response, re.Request.Body, MaxFormBodyBytes)
	rawBody, err := io.ReadAll(io.LimitReader(re.Request.Body, MaxFormBodyBytes+1))
	if err != nil || int64(len(rawBody)) > MaxFormBodyBytes {
		return re.BadRequestError("Submission payload exceeds maximum allowed size (64 KiB).", nil)
	}

	fields := map[string]any{}
	ct := strings.ToLower(strings.TrimSpace(re.Request.Header.Get("Content-Type")))
	wantsJSON := strings.Contains(strings.ToLower(re.Request.Header.Get("Accept")), "application/json") || strings.HasPrefix(ct, "application/json")
	if strings.HasPrefix(ct, "application/json") {
		if err := json.Unmarshal(rawBody, &fields); err != nil {
			return re.BadRequestError("Invalid JSON submission.", nil)
		}
	} else {
		vals, err := url.ParseQuery(string(rawBody))
		if err != nil {
			return re.BadRequestError("Invalid form submission.", nil)
		}
		for k, v := range vals {
			if len(v) == 1 {
				fields[k] = v[0]
			} else if len(v) > 1 {
				fields[k] = v
			}
		}
	}

	honeypotName := formRec.GetString("honeypot_field")
	if honeypotName == "" {
		honeypotName = "_hp"
	}
	challengeToken := ""
	if rawC, ok := fields["_challenge"]; ok && rawC != nil {
		challengeToken = strings.TrimSpace(fmt.Sprint(rawC))
	}
	challengeSolution := ""
	if rawS, ok := fields["_solution"]; ok && rawS != nil {
		challengeSolution = strings.TrimSpace(fmt.Sprint(rawS))
	}
	rawT, hasT := fields["_t"]

	spamReason := ""
	if hpVal := strings.TrimSpace(fmt.Sprint(fields[honeypotName])); fields[honeypotName] != nil && hpVal != "" {
		spamReason = "honeypot"
	}
	if spamReason == "" {
		if challengeToken != "" || challengeSolution != "" {
			spamReason = verifyFormChallenge(re.App, slug, challengeToken, challengeSolution, formRec.GetInt("min_submit_ms"), time.Now().UTC())
		} else if formRec.GetBool("require_challenge") {
			spamReason = "challenge_missing"
		} else if formRec.GetInt("min_submit_ms") > 0 && hasT {
			if ms, err := strconv.ParseInt(strings.TrimSpace(fmt.Sprint(rawT)), 10, 64); err == nil && ms >= 0 && ms < int64(formRec.GetInt("min_submit_ms")) {
				spamReason = "too_fast"
			}
		}
	}
	if spamReason == "" {
		if sfs := strings.TrimSpace(re.Request.Header.Get("Sec-Fetch-Site")); sfs != "" && !strings.EqualFold(sfs, "same-origin") {
			spamReason = "cross_site"
		}
	}

	// Capture optional safe relative _redirect before cleaning internal fields.
	customRedirect := ""
	if rawR, ok := fields["_redirect"]; ok {
		cand := strings.TrimSpace(fmt.Sprint(rawR))
		if validRelativeRedirect(cand) {
			customRedirect = cand
		}
	}
	delete(fields, honeypotName)
	delete(fields, "_t")
	delete(fields, "_redirect")
	delete(fields, "_challenge")
	delete(fields, "_solution")

	if len(fields) == 0 && spamReason == "" {
		return re.BadRequestError("Please fill out at least one field before submitting.", nil)
	}
	if len(fields) > 50 {
		return re.BadRequestError("Too many fields in submission.", nil)
	}

	senderName := firstNonEmptyField(fields, "name", "full_name", "fullname", "sender", "your_name")
	senderEmail := firstNonEmptyField(fields, "email", "email_address", "mail", "reply_to")
	summary := firstNonEmptyField(fields, "message", "body", "comment", "notes", "subject", "inquiry")
	if spamReason == "" {
		spamReason = detectContentSpam(fields, senderName)
	}
	if spamReason == "" {
		blockedList := parseBlockedDomains(formRec.GetString("blocked_domains"))
		if matchesBlockedDomains(blockedList, senderEmail, fields) {
			spamReason = "blocked_sender"
		}
	}
	if spamReason == "" && isRepeatSpammer(re.App, senderEmail) {
		spamReason = "repeat_spammer"
	}
	if summary == "" {
		// Fall back to compact key=value summary.
		parts := make([]string, 0, 3)
		for k, v := range fields {
			if s := strings.TrimSpace(fmt.Sprint(v)); s != "" {
				parts = append(parts, k+": "+s)
				if len(parts) >= 3 {
					break
				}
			}
		}
		summary = strings.Join(parts, " · ")
	}
	summary = truncateStr(summary, 240)
	senderName = truncateStr(senderName, 120)
	senderEmail = truncateStr(senderEmail, 160)

	payloadBytes, _ := json.Marshal(fields)
	pagePath := "/"
	if ref := re.Request.Referer(); ref != "" {
		if u, err := url.Parse(ref); err == nil && u.Path != "" {
			pagePath = normalizeAnalyticsPath(u.Path)
		}
	}
	country := extractCountry(re.Request)
	var ipHash string
	if eng := getAnalyticsEngine(re.App); eng != nil {
		_, ipHash = eng.hashVisitor(re.Request, time.Now().UTC())
	}

	status := "unread"
	if spamReason != "" {
		status = "spam"
	}

	subCol, err := re.App.FindCachedCollectionByNameOrId("site_submissions")
	if err != nil {
		return re.InternalServerError("Submissions collection missing.", err)
	}
	subRec := core.NewRecord(subCol)
	subRec.Set("form_id", formRec.Id)
	subRec.Set("form_slug", slug)
	subRec.Set("status", status)
	subRec.Set("sender_name", senderName)
	subRec.Set("sender_email", senderEmail)
	subRec.Set("summary", summary)
	subRec.Set("payload_json", string(payloadBytes))
	subRec.Set("page_path", pagePath)
	subRec.Set("country", country)
	subRec.Set("ip_hash", ipHash)
	subRec.Set("spam_reason", spamReason)
	if err := re.App.Save(subRec); err != nil {
		return re.InternalServerError("Could not store submission.", err)
	}

	if spamReason == "" {
		wakestream.Ring(re.App, formRec.Id)
		wakewebhook.Notify(re.App, wakewebhook.Event{
			Event:    "submission.received",
			TopicID:  formRec.Id,
			RecordID: subRec.Id,
			Summary:  fmt.Sprintf("New contact message on /%s", slug),
		})
		if eng := getAnalyticsEngine(re.App); eng != nil {
			eng.RecordFromRequest(re.Request, "form_submit", "form:"+slug, pagePath, "direct", "", "", "", 0, map[string]any{"form": slug})
		}
		// Fire async notification (webhook / optional Resend) without blocking the visitor.
		webhookURL := strings.TrimSpace(formRec.GetString("notify_webhook_url"))
		webhookSecret := strings.TrimSpace(formRec.GetString("notify_webhook_secret"))
		webhookFmt := strings.TrimSpace(formRec.GetString("notify_webhook_format"))
		emailTo := strings.TrimSpace(formRec.GetString("notify_email_to"))
		resendKey, resendFrom := getResendConfig(re.App)
		subCopy := recordToSiteSubmission(subRec)
		siteDomain := CustomDomain()
		if siteDomain == "" {
			siteDomain = re.Request.Host
		}
		if webhookURL != "" {
			go deliverFormWebhookWithRetry(re.App, formRec.Id, webhookURL, webhookFmt, webhookSecret, siteDomain, subCopy)
		}
		if emailTo != "" && resendKey != "" {
			go sendFormResendEmail(resendKey, resendFrom, emailTo, siteDomain, subCopy)
		}
	}

	// Always return a neutral success response (even for honeypot spam, so bots don't adapt).
	if wantsJSON {
		return re.JSON(http.StatusOK, map[string]any{"ok": true, "id": subRec.Id})
	}
	target := customRedirect
	if target == "" {
		if def := strings.TrimSpace(formRec.GetString("success_redirect")); validRelativeRedirect(def) {
			target = def
		}
	}
	if target != "" {
		return re.Redirect(http.StatusSeeOther, target)
	}
	re.Response.Header().Set("Content-Type", "text/html; charset=utf-8")
	re.Response.Header().Set("X-Content-Type-Options", "nosniff")
	re.Response.WriteHeader(http.StatusOK)
	_, err = re.Response.Write([]byte(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Message received</title><style>body{font-family:system-ui,-apple-system,sans-serif;max-width:460px;margin:12vh auto;padding:24px;color:#111827;line-height:1.5}a{color:#275d45;text-decoration:none;font-weight:600}a:hover{text-decoration:underline}</style></head><body><h1>Message sent</h1><p>Thanks for reaching out — your message has been received.</p><p><a href="/">← Back to site</a></p></body></html>`))
	return err
}

func validRelativeRedirect(p string) bool {
	if p == "" || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.ContainsAny(p, "\\\r\n") {
		return false
	}
	return true
}

func detectContentSpam(fields map[string]any, senderName string) string {
	urlCount := 0
	var msgVal string
	hasMsgKey := false
	for k, v := range fields {
		s := ""
		if v != nil {
			s = strings.TrimSpace(fmt.Sprint(v))
			if s == "<nil>" {
				s = ""
			}
		}
		if strings.EqualFold(strings.TrimSpace(k), "message") {
			hasMsgKey = true
			msgVal = s
		}
		if s == "" {
			continue
		}
		if bbcodeLinkRe.MatchString(s) {
			return "bbcode"
		}
		urlCount += len(rawURLRe.FindAllString(s, -1))
	}
	if hasMsgKey && msgVal == "" {
		return "empty_message"
	}
	if len(senderName) >= 4 && msgVal != "" && strings.EqualFold(senderName, msgVal) {
		return "duplicate_name_message"
	}
	if urlCount >= 3 {
		return "too_many_links"
	}
	return ""
}

func matchesBlockedDomains(blocked []string, senderEmail string, fields map[string]any) bool {
	if len(blocked) == 0 {
		return false
	}
	emailLower := strings.ToLower(strings.TrimSpace(senderEmail))
	senderDom := ""
	if at := strings.LastIndex(emailLower, "@"); at > 0 && at+1 < len(emailLower) {
		senderDom = strings.TrimPrefix(emailLower[at+1:], "www.")
	}
	msgHosts := []string{}
	for _, v := range fields {
		if v == nil {
			continue
		}
		for _, raw := range rawURLRe.FindAllString(fmt.Sprint(v), -1) {
			if u, err := url.Parse(raw); err == nil && u.Hostname() != "" {
				msgHosts = append(msgHosts, strings.TrimPrefix(strings.ToLower(u.Hostname()), "www."))
			}
		}
	}
	for _, entry := range blocked {
		if entry == "" {
			continue
		}
		if strings.Contains(entry, "@") {
			if emailLower != "" && emailLower == entry {
				return true
			}
			continue
		}
		dom := strings.TrimPrefix(entry, "www.")
		if senderDom != "" && (senderDom == dom || strings.HasSuffix(senderDom, "."+dom)) {
			return true
		}
		for _, host := range msgHosts {
			if host == dom || strings.HasSuffix(host, "."+dom) {
				return true
			}
		}
	}
	return false
}

func isRepeatSpammer(app core.App, senderEmail string) bool {
	emailLower := strings.ToLower(strings.TrimSpace(senderEmail))
	if emailLower == "" || !strings.Contains(emailLower, "@") {
		return false
	}
	var found int
	err := app.DB().NewQuery(
		"SELECT 1 FROM site_submissions WHERE status = 'spam' AND LOWER(sender_email) = {:email} LIMIT 1",
	).Bind(dbx.Params{"email": emailLower}).Row(&found)
	return err == nil && found == 1
}

func firstNonEmptyField(fields map[string]any, keys ...string) string {
	for _, want := range keys {
		for k, v := range fields {
			if strings.EqualFold(strings.TrimSpace(k), want) {
				if s := strings.TrimSpace(fmt.Sprint(v)); s != "" && s != "<nil>" {
					return s
				}
			}
		}
	}
	return ""
}

const (
	PocketContextSignatureHeader = "X-PocketContext-Signature"
	PocketContextEventHeader     = "X-PocketContext-Event"
	PocketContextDeliveryHeader  = "X-PocketContext-Delivery"
	maxWebhookSecretBytes        = 1024
)

var (
	// Test-only hooks for loopback webhook delivery verification.
	allowPrivateWebhookForTest bool
	webhookRetryBaseDelay      = 2 * time.Second
)

func validateWebhookSecret(raw string) error {
	if len(raw) > maxWebhookSecretBytes {
		return errors.New("webhook signing secret is too long (max 1024 bytes)")
	}
	if strings.ContainsAny(raw, "\r\n\x00") {
		return errors.New("webhook signing secret contains invalid characters")
	}
	return nil
}

func signWebhookPayload(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func validatePublicWebhookURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil {
		return errors.New("webhook URL must be a valid https:// URL")
	}
	if allowPrivateWebhookForTest {
		if u.Scheme != "https" && u.Scheme != "http" {
			return errors.New("webhook URL must be http:// or https://")
		}
		return nil
	}
	if u.Scheme != "https" {
		return errors.New("webhook URL must be a valid https:// URL")
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".localhost") {
		return errors.New("webhook URL must target a public internet host")
	}
	if ip := net.ParseIP(host); ip != nil && isPrivateOrLocalIP(ip) {
		return errors.New("webhook URL cannot target private or loopback IP addresses")
	}
	return nil
}

func isPrivateOrLocalIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
}

func safeOutboundClient() *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	return &http.Client{
		Timeout: 12 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				if allowPrivateWebhookForTest {
					return dialer.DialContext(ctx, network, addr)
				}
				host, port, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, err
				}
				ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
				if err != nil || len(ips) == 0 {
					return nil, errors.New("could not resolve webhook host")
				}
				for _, ip := range ips {
					if isPrivateOrLocalIP(ip.IP) {
						return nil, errors.New("blocked private IP egress")
					}
				}
				return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
			},
		},
	}
}

func sanitizeWebhookError(err error, rawURL, secret string) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if rawURL != "" {
		msg = strings.ReplaceAll(msg, rawURL, "[webhook-url]")
	}
	if secret != "" {
		msg = strings.ReplaceAll(msg, secret, "[redacted]")
	}
	return truncateStr(strings.TrimSpace(msg), 240)
}

func recordFormWebhookTelemetry(app core.App, formID string, status int, errMsg string) {
	if app == nil || formID == "" {
		return
	}
	rec, err := app.FindRecordById("site_forms", formID)
	if err != nil {
		return
	}
	rec.Set("webhook_last_status", status)
	rec.Set("webhook_last_error", truncateStr(errMsg, 240))
	rec.Set("webhook_last_delivery_at", utcNowRFC3339())
	_ = app.Save(rec)
}

func deliverFormWebhookWithRetry(app core.App, formID, rawURL, format, secret, siteDomain string, sub SiteSubmission) {
	var status int
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * webhookRetryBaseDelay)
		}
		status, err = sendFormWebhook(rawURL, format, secret, siteDomain, sub, false)
		if err == nil && status >= 200 && status < 300 {
			break
		}
		if status >= 400 && status < 500 && status != http.StatusTooManyRequests {
			break
		}
	}
	recordFormWebhookTelemetry(app, formID, status, sanitizeWebhookError(err, rawURL, secret))
}

func sendFormWebhook(rawURL, format, secret, siteDomain string, sub SiteSubmission, isTest bool) (int, error) {
	if err := validatePublicWebhookURL(rawURL); err != nil {
		return 0, err
	}
	if format == "" || format == "auto" {
		l := strings.ToLower(rawURL)
		switch {
		case strings.Contains(l, "hooks.slack.com"):
			format = "slack"
		case strings.Contains(l, "discord.com/api/webhooks") || strings.Contains(l, "discordapp.com/api/webhooks"):
			format = "discord"
		case strings.Contains(l, "ntfy.sh"):
			format = "ntfy"
		default:
			format = "generic"
		}
	}
	title := fmt.Sprintf("New %s message on %s", sub.FormSlug, siteDomain)
	line := strings.TrimSpace(fmt.Sprintf("%s (%s): %s", sub.SenderName, sub.SenderEmail, sub.Summary))

	var body []byte
	contentType := "application/json"
	switch format {
	case "slack":
		body, _ = json.Marshal(map[string]any{"text": fmt.Sprintf("*%s*\n%s", title, line)})
	case "discord":
		body, _ = json.Marshal(map[string]any{"content": fmt.Sprintf("**%s**\n%s", title, line)})
	case "ntfy":
		contentType = "text/plain; charset=utf-8"
		body = []byte(title + "\n" + line)
	default:
		env := map[string]any{
			"event":      "form.submission",
			"site":       siteDomain,
			"form":       sub.FormSlug,
			"submission": sub,
		}
		if isTest {
			env["test"] = true
		}
		body, _ = json.Marshal(env)
	}
	req, err := http.NewRequest(http.MethodPost, rawURL, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("User-Agent", "PocketContext-Sites/0.2")
	req.Header.Set(PocketContextEventHeader, "form.submission")
	if sub.ID != "" {
		req.Header.Set(PocketContextDeliveryHeader, sub.ID)
	}
	if secret != "" {
		req.Header.Set(PocketContextSignatureHeader, signWebhookPayload(secret, body))
	}
	resp, err := safeOutboundClient().Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
	}
	return resp.StatusCode, nil
}

func sendFormResendEmail(apiKey, fromEmail, toEmail, siteDomain string, sub SiteSubmission) error {
	if fromEmail == "" {
		fromEmail = "notifications@" + siteDomain
	}
	payload := map[string]any{
		"from":    fromEmail,
		"to":      []string{toEmail},
		"subject": fmt.Sprintf("[%s] New %s submission", siteDomain, sub.FormSlug),
		"html": fmt.Sprintf(
			"<p><strong>New submission on %s (%s)</strong></p><p><strong>From:</strong> %s &lt;%s&gt;</p><p>%s</p>",
			html.EscapeString(siteDomain),
			html.EscapeString(sub.FormSlug),
			html.EscapeString(sub.SenderName),
			html.EscapeString(sub.SenderEmail),
			html.EscapeString(sub.Summary),
		),
	}
	if sub.SenderEmail != "" {
		payload["reply_to"] = sub.SenderEmail
	}
	b, _ := json.Marshal(payload)
	req, err := http.NewRequest(http.MethodPost, "https://api.resend.com/emails", bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := safeOutboundClient().Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("Resend returned HTTP %d", resp.StatusCode)
	}
	return nil
}
