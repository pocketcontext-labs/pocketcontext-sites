package sitesruntime

import (
	"fmt"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
)

const (
	MaxSingleFileBytes    int64 = 50 << 20  // 50 MiB max per single file
	MaxInlinePublishBytes int64 = 2 << 20   // 2 MiB max total inline content per MCP call
	MaxUploadLinkBytes    int64 = 95 << 20  // safely below Cloudflare's 100 MB request cap
	MaxReleaseBytes       int64 = 500 << 20 // 500 MiB max per release
	MaxReleaseFiles             = 2000
	MaxMediaUploadBytes   int64 = 25 << 20
	MaxFormBodyBytes      int64 = 64 << 10 // 64 KiB contact form payload cap
	MaxAnalyticsBodyBytes int64 = 4 << 10
	MaxLocalBlobCache     int64 = 1 << 30 // 1 GiB LRU cap on 2 GiB Drop 1x volume
	MaxRawAnalyticsRows         = 250000
	DefaultRetentionDays        = 30
)

var (
	formSlugPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
	sha256Pattern   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	hashedAssetRe   = regexp.MustCompile(`(?:^|[-_.])[0-9a-fA-F]{8,}\.[A-Za-z0-9]+$`)
)

type apiError struct {
	Status  int
	Message string
}

func (e *apiError) Error() string { return e.Message }

func badRequest(msg string) error { return &apiError{Status: http.StatusBadRequest, Message: msg} }
func notFound(msg string) error   { return &apiError{Status: http.StatusNotFound, Message: msg} }
func conflict(msg string) error   { return &apiError{Status: http.StatusConflict, Message: msg} }
func forbidden(msg string) error  { return &apiError{Status: http.StatusForbidden, Message: msg} }

// SiteSettings mirrors the singleton workspace settings (with secrets masked on JSON output).
type SiteSettings struct {
	ActiveReleaseID        string   `json:"active_release_id"`
	AnalyticsEnabled       bool     `json:"analytics_enabled"`
	AnalyticsInjectScript  bool     `json:"analytics_inject_script"`
	AnalyticsRetentionDays int      `json:"analytics_retention_days"`
	CleanURLs              bool     `json:"clean_urls"`
	ResendConfigured       bool     `json:"resend_configured"`
	ResendFromEmail        string   `json:"resend_from_email,omitempty"`
	MCPRedirectExceptions  []string `json:"mcp_redirect_exceptions,omitempty"`
	Revision               int      `json:"revision"`
}

type SiteRelease struct {
	ID              string `json:"id"`
	Version         int    `json:"version"`
	Status          string `json:"status"`
	Message         string `json:"message"`
	FileCount       int    `json:"file_count"`
	TotalBytes      int64  `json:"total_bytes"`
	ManifestSHA256  string `json:"manifest_sha256"`
	ParentReleaseID string `json:"parent_release_id,omitempty"`
	Actor           string `json:"actor"`
	ReportedAgent   string `json:"reported_agent,omitempty"`
	PublishedAt     string `json:"published_at,omitempty"`
	Created         string `json:"created"`
	Active          bool   `json:"active"`
}

type SiteFile struct {
	ID          string `json:"id"`
	ReleaseID   string `json:"release_id"`
	Path        string `json:"path"`
	SHA256      string `json:"sha256"`
	ContentType string `json:"content_type"`
	SizeBytes   int64  `json:"size_bytes"`
	IsHTML      bool   `json:"is_html"`
}

type SiteMedia struct {
	ID            string `json:"id"`
	Filename      string `json:"filename"`
	SuggestedPath string `json:"suggested_path"`
	SHA256        string `json:"sha256"`
	ContentType   string `json:"content_type"`
	SizeBytes     int64  `json:"size_bytes"`
	Width         int    `json:"width,omitempty"`
	Height        int    `json:"height,omitempty"`
	AltText       string `json:"alt_text,omitempty"`
	PreviewURL    string `json:"preview_url"`
	Created       string `json:"created"`
}

type SiteRedirect struct {
	ID          string `json:"id"`
	SourcePath  string `json:"source_path"`
	Destination string `json:"destination"`
	StatusCode  int    `json:"status_code"`
	Enabled     bool   `json:"enabled"`
	Created     string `json:"created"`
	Updated     string `json:"updated"`
}

type SiteForm struct {
	ID                  string   `json:"id"`
	Slug                string   `json:"slug"`
	Name                string   `json:"name"`
	Enabled             bool     `json:"enabled"`
	HoneypotField       string   `json:"honeypot_field"`
	MinSubmitMs         int      `json:"min_submit_ms"`
	RequireChallenge    bool     `json:"require_challenge"`
	BlockedDomains      []string `json:"blocked_domains,omitempty"`
	SuccessRedirect         string   `json:"success_redirect,omitempty"`
	WebhookConfigured       bool     `json:"webhook_configured"`
	WebhookSecretConfigured bool     `json:"webhook_secret_configured"`
	NotifyWebhookFormat     string   `json:"notify_webhook_format"`
	NotifyEmailTo           string   `json:"notify_email_to,omitempty"`
	WebhookLastStatus       int      `json:"webhook_last_status,omitempty"`
	WebhookLastError        string   `json:"webhook_last_error,omitempty"`
	WebhookLastDeliveryAt   string   `json:"webhook_last_delivery_at,omitempty"`
	EndpointPath            string   `json:"endpoint_path"`
	ChallengePath       string   `json:"challenge_path"`
	SubmissionsCount    int      `json:"submissions_count,omitempty"`
	UnreadCount         int      `json:"unread_count,omitempty"`
	Created             string   `json:"created"`
}

type SiteSubmission struct {
	ID          string         `json:"id"`
	FormID      string         `json:"form_id"`
	FormSlug    string         `json:"form_slug"`
	Status      string         `json:"status"`
	SenderName  string         `json:"sender_name,omitempty"`
	SenderEmail string         `json:"sender_email,omitempty"`
	Summary     string         `json:"summary,omitempty"`
	Payload     map[string]any `json:"payload"`
	PagePath    string         `json:"page_path,omitempty"`
	Country     string         `json:"country,omitempty"`
	SpamReason  string         `json:"spam_reason,omitempty"`
	Created     string         `json:"created"`
}

type WorkspaceInfo struct {
	DropAppID           string       `json:"drop_app_id,omitempty"`
	CustomDomain        string       `json:"custom_domain,omitempty"`
	DropDomain          string       `json:"drop_domain,omitempty"`
	SiteURL             string       `json:"site_url,omitempty"`
	AppURL              string       `json:"app_url"`
	ManageURL           string       `json:"manage_url,omitempty"`
	SupportURL          string       `json:"support_url,omitempty"`
	PublicStatus        string       `json:"public_status"`
	PublicServingNotice string       `json:"public_serving_notice,omitempty"`
	ActiveRelease       *SiteRelease `json:"active_release,omitempty"`
	ReleaseCount        int          `json:"release_count"`
	MediaCount          int          `json:"media_count"`
	RedirectCount       int          `json:"redirect_count"`
	UnreadSubmissions   int          `json:"unread_submissions"`
	TotalSubmissions    int          `json:"total_submissions"`
	LiveVisitors        int          `json:"live_visitors"`
	Settings            SiteSettings `json:"settings"`
	Forms               []SiteForm   `json:"forms"`
	LocalBlobBytes      int64        `json:"local_blob_bytes"`
	LocalBlobCount      int          `json:"local_blob_count"`
}

// DropAppID returns the canonical Drop app record ID (without NibRunner's "d-" prefix)
// so callers and agents can pass it directly to PocketContext Drop APIs and MCP tools.
func DropAppID() string {
	id := strings.TrimSpace(os.Getenv("DROP_APP_ID"))
	if id == "" {
		id = strings.TrimSpace(os.Getenv("CREW_DROP_APP_ID"))
	}
	return strings.TrimPrefix(id, "d-")
}

func CustomDomain() string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(os.Getenv("DROP_CUSTOM_DOMAIN")), "."))
}

func DropDomain() string {
	d := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(os.Getenv("DROP_DOMAIN")), "."))
	if d == "" {
		d = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(os.Getenv("POCKETCONTEXT_DOMAIN")), "."))
	}
	return d
}

func ManageURL() string {
	return strings.TrimSpace(os.Getenv("DROP_APP_MANAGE_URL"))
}

func SupportURL() string {
	return strings.TrimSpace(os.Getenv("DROP_APP_SUPPORT_URL"))
}

var localPreviewHost atomic.Value

// SetLocalPreviewHost enables single-origin local preview routing for one
// explicit preview hostname (foreground local `serve --preview-host` only).
// When set and DROP_CUSTOM_DOMAIN is empty, requests on localhost:<port> are
// treated as public static-site requests while 127.0.0.1:<port> stays private
// for CLI and authenticated Admin APIs.
func SetLocalPreviewHost(host string) {
	clean := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	localPreviewHost.Store(clean)
}

// LocalPreviewHost returns the active local preview hostname, or "".
func LocalPreviewHost() string {
	v, _ := localPreviewHost.Load().(string)
	return v
}

// IsCustomDomainRequest reports whether the request arrived on DROP_CUSTOM_DOMAIN
// (or on localhost during an explicit local --preview-host session).
func IsCustomDomainRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(r.Host))
	if idx := strings.LastIndex(host, ":"); idx > 0 && !strings.Contains(host[idx:], "]") {
		host = host[:idx]
	}
	host = strings.TrimSuffix(host, ".")
	if custom := CustomDomain(); custom != "" {
		return host == custom
	}
	return LocalPreviewHost() != "" && host == "localhost"
}

func AppBaseURL(r *http.Request) string {
	if d := DropDomain(); d != "" {
		return "https://" + d
	}
	if r != nil && r.Host != "" {
		scheme := "https"
		if strings.HasPrefix(r.Host, "127.0.0.1") || strings.HasPrefix(r.Host, "localhost") {
			scheme = "http"
		}
		return scheme + "://" + r.Host
	}
	return "http://127.0.0.1:8106"
}

// NormalizeSitePath validates and canonicalizes a static file path inside a release.
// Always starts with "/", uses forward slashes, rejects traversal, backslashes,
// null bytes, control chars, and reserved system namespaces (/api, /_s, /_/, /oauth, /mcp, /bundle).
func NormalizeSitePath(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", badRequest("File path is required.")
	}
	if strings.ContainsAny(s, "\\\x00\r\n?#") {
		return "", badRequest(fmt.Sprintf("Invalid characters in path %q.", raw))
	}
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	for _, seg := range strings.Split(s, "/") {
		if seg == ".." || seg == "." {
			return "", badRequest(fmt.Sprintf("Path traversal is not allowed: %q.", raw))
		}
	}
	cleaned := path.Clean(s)
	if cleaned == "/" || cleaned == "" || !strings.HasPrefix(cleaned, "/") {
		return "", badRequest(fmt.Sprintf("File path must name a file, not a directory: %q.", raw))
	}
	if len(cleaned) > 512 {
		return "", badRequest("File path exceeds 512 characters.")
	}
	lower := strings.ToLower(cleaned)
	for _, reserved := range []string{"/api/", "/_s/", "/_/", "/oauth/", "/bundle/", "/.well-known/"} {
		if strings.HasPrefix(lower, reserved) || lower == strings.TrimSuffix(reserved, "/") {
			return "", badRequest(fmt.Sprintf("Path %q uses a reserved namespace.", cleaned))
		}
	}
	if lower == "/mcp" || strings.HasPrefix(lower, "/mcp/") || lower == "/up" {
		return "", badRequest(fmt.Sprintf("Path %q uses a reserved route.", cleaned))
	}
	return cleaned, nil
}

// DetectContentType chooses a safe, accurate MIME type from extension and bytes.
func DetectContentType(filePath string, data []byte) string {
	ext := strings.ToLower(filepath.Ext(filePath))
	switch ext {
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".js", ".mjs":
		return "application/javascript; charset=utf-8"
	case ".json", ".webmanifest":
		return "application/json; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".xml":
		return "application/xml; charset=utf-8"
	case ".txt", ".md":
		return "text/plain; charset=utf-8"
	case ".ico":
		return "image/x-icon"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".avif":
		return "image/avif"
	case ".woff2":
		return "font/woff2"
	case ".woff":
		return "font/woff"
	case ".ttf":
		return "font/ttf"
	case ".otf":
		return "font/otf"
	case ".pdf":
		return "application/pdf"
	case ".mp4":
		return "video/mp4"
	case ".webm":
		return "video/webm"
	case ".mp3":
		return "audio/mpeg"
	}
	if ext != "" {
		if t := mime.TypeByExtension(ext); t != "" {
			return t
		}
	}
	if len(data) > 0 {
		detected := http.DetectContentType(data)
		// Never promote unknown extensionless bytes to executable HTML.
		if strings.HasPrefix(detected, "text/html") {
			return "text/plain; charset=utf-8"
		}
		return detected
	}
	return "application/octet-stream"
}

func isHTMLContentType(ct string) bool {
	ct = strings.ToLower(strings.TrimSpace(ct))
	return strings.HasPrefix(ct, "text/html")
}

func isTextContentType(ct string) bool {
	ct = strings.ToLower(strings.TrimSpace(ct))
	return strings.HasPrefix(ct, "text/") ||
		strings.HasPrefix(ct, "application/javascript") ||
		strings.HasPrefix(ct, "application/json") ||
		strings.HasPrefix(ct, "application/xml") ||
		strings.HasPrefix(ct, "image/svg+xml")
}

func sanitizeFilename(name string) string {
	base := filepath.Base(strings.ReplaceAll(strings.TrimSpace(name), "\\", "/"))
	base = strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			return r
		}
		if r == ' ' {
			return '-'
		}
		return -1
	}, base)
	base = strings.TrimLeft(base, ".")
	if base == "" {
		return "file"
	}
	if len(base) > 120 {
		ext := filepath.Ext(base)
		base = base[:120-len(ext)] + ext
	}
	return base
}

func extractTextExcerpt(filePath, contentType string, data []byte) string {
	if !isTextContentType(contentType) || len(data) == 0 {
		return ""
	}
	limit := len(data)
	if limit > 32768 {
		limit = 32768
	}
	s := string(data[:limit])
	if isHTMLContentType(contentType) {
		// Strip script/style blocks and HTML tags for clean FTS5 search.
		s = stripHTMLTags(s)
	}
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 4000 {
		s = s[:4000]
	}
	return s
}

func stripHTMLTags(s string) string {
	lower := strings.ToLower(s)
	for _, tag := range []string{"script", "style"} {
		for {
			start := strings.Index(lower, "<"+tag)
			if start < 0 {
				break
			}
			end := strings.Index(lower[start:], "</"+tag+">")
			if end < 0 {
				s = s[:start]
				lower = lower[:start]
				break
			}
			cutEnd := start + end + len(tag) + 3
			s = s[:start] + " " + s[cutEnd:]
			lower = lower[:start] + " " + lower[cutEnd:]
		}
	}
	var b strings.Builder
	b.Grow(len(s))
	inTag := false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '<':
			inTag = true
			b.WriteByte(' ')
		case '>':
			inTag = false
		default:
			if !inTag {
				b.WriteByte(s[i])
			}
		}
	}
	return b.String()
}
