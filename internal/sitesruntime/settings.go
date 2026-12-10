package sitesruntime

import (
	"encoding/json"
	"net/url"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

func getSettingsRecord(app core.App) (*core.Record, error) {
	rec, err := app.FindFirstRecordByData("sites_settings", "singleton", "default")
	if err == nil {
		return rec, nil
	}
	if err := ensureDefaultSettings(app); err != nil {
		return nil, err
	}
	return app.FindFirstRecordByData("sites_settings", "singleton", "default")
}

func getSettings(app core.App) SiteSettings {
	rec, err := getSettingsRecord(app)
	if err != nil {
		return SiteSettings{
			AnalyticsEnabled:       true,
			AnalyticsInjectScript:  true,
			AnalyticsRetentionDays: DefaultRetentionDays,
			CleanURLs:              true,
			Revision:               1,
		}
	}
	var exceptions []string
	if raw := strings.TrimSpace(rec.GetString("mcp_redirect_exceptions")); raw != "" {
		_ = json.Unmarshal([]byte(raw), &exceptions)
	}
	ret := rec.GetInt("analytics_retention_days")
	if ret <= 0 {
		ret = DefaultRetentionDays
	}
	return SiteSettings{
		ActiveReleaseID:        rec.GetString("active_release_id"),
		AnalyticsEnabled:       rec.GetBool("analytics_enabled"),
		AnalyticsInjectScript:  rec.GetBool("analytics_inject_script"),
		AnalyticsRetentionDays: ret,
		CleanURLs:              rec.GetBool("clean_urls"),
		ResendConfigured:       strings.TrimSpace(rec.GetString("resend_api_key")) != "",
		ResendFromEmail:        rec.GetString("resend_from_email"),
		MCPRedirectExceptions:  exceptions,
		Revision:               rec.GetInt("revision"),
	}
}

func getResendConfig(app core.App) (apiKey, fromEmail string) {
	rec, err := getSettingsRecord(app)
	if err != nil {
		return "", ""
	}
	return strings.TrimSpace(rec.GetString("resend_api_key")), strings.TrimSpace(rec.GetString("resend_from_email"))
}

// MCPRedirectExceptions supplies pocketcontext-core's dynamic owner-managed OAuth redirect exceptions.
func MCPRedirectExceptions(app core.App) ([]string, error) {
	s := getSettings(app)
	return s.MCPRedirectExceptions, nil
}

func validateRedirectExceptions(items []string) ([]string, error) {
	seen := map[string]bool{}
	out := make([]string, 0, len(items))
	for _, raw := range items {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		u, err := url.Parse(v)
		if err != nil || u.Scheme == "" || u.Scheme == "http" || u.Scheme == "https" || u.Scheme == "javascript" || u.Scheme == "data" {
			return nil, badRequest("MCP redirect exceptions must be custom native app URI schemes (not http/https/javascript).")
		}
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out, nil
}
